package e2e_test

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/e2e"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// safeOutput is the JSON output of `arbot safe`.
type safeOutput struct {
	Safe            ethrpc.Address   `json:"safe"`
	ChainID         uint64           `json:"chainId"`
	SafeBlock       uint64           `json:"safeBlock"`
	Block           uint64           `json:"block,omitempty"`
	Singleton       ethrpc.Address   `json:"singleton"`
	Owners          []ethrpc.Address `json:"owners"`
	OwnerCount      *big.Int         `json:"ownerCount"`
	Threshold       *big.Int         `json:"threshold"`
	Nonce           *big.Int         `json:"nonce"`
	Modules         []ethrpc.Address `json:"modules"`
	FallbackHandler ethrpc.Address   `json:"fallbackHandler"`
	Guard           ethrpc.Address   `json:"guard"`
	ModuleGuard     ethrpc.Address   `json:"moduleGuard"`
}

// TestSafe runs `arbot safe` on a Safe 1.3.0 that the singleton's setup set up
// on the Mainnet node, with a guard set before the proposal, and a module guard
// set after it, which the evidence must not include, and on a second Safe
// before and after a settings change.
func TestSafe(t *testing.T) {
	t.Parallel()
	n := e2e.NewTestnet(t)
	r := n.Propose(nil)
	if r.Transaction.ChainID.Uint64() != ethrpc.Mainnet {
		t.Fatalf("Safe transaction is for chain %s, want Ethereum Mainnet", r.Transaction.ChainID)
	}
	mainnet, safe := n.Mainnet, r.Transaction.Safe
	owner, other := ethrpc.Address{0: 0x0e, 19: 1}, ethrpc.Address{0: 0x0e, 19: 2}
	guard, moduleGuard := ethrpc.Address{0: 0x6a, 19: 1}, ethrpc.Address{0: 0x36, 19: 1}
	// set sets the setting at the hash of name to address, as the singleton would.
	set := func(name string, address ethrpc.Address) {
		var value ethrpc.Hash
		copy(value[12:], address[:])
		mainnet.RPC(nil, "anvil_setStorageAt", safe, ethrpc.Hash(keccak256.Hash([]byte(name))), value)
	}

	// The Mainnet node's blocks are earlier than the proposal until it mines up to
	// it.
	mainnet.SetBalance(owner, new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil))
	n.SetupSafe(mainnet, safe, singleton130, owner, other)
	set("guard_manager.guard.address", guard)

	// A second Safe, which raises its threshold to two in a Safe transaction before
	// the proposal. The Mainnet node only keeps the states of its last 128 blocks,
	// which -block reads, so the node mines up to just before the proposal first.
	mainnet.MineUntil(n.Header(r.Block).Time().Add(-3 * time.Minute))
	second, third := ethrpc.Address{0: 0x5a, 19: 0xf3}, ethrpc.Address{0: 0x0e, 19: 3}
	n.SetupSafe(mainnet, second, singleton130, owner, third)
	changeThreshold := safenet.SafeTransaction{
		To: second, Value: new(big.Int), Data: solabi.Call(solabi.Selector("changeThreshold(uint256)"), uint64(2)),
		SafeTxGas: new(big.Int), BaseGas: new(big.Int), GasPrice: new(big.Int),
	}
	changed := mainnet.Transact(owner, second, n.ExecCalldata(&changeThreshold, owner))
	beforeChange := uint64(changed.BlockNumber) - 1
	mainnet.MineUntil(n.Header(r.Block).Time())
	set("module_manager.module_guard.address", moduleGuard)
	mainnet.MineUntil(n.Header(r.Block).Time().Add(time.Minute))

	arbot := n.Arbot()
	info := arbot.Run(t, "info", "-json", r.ID.String())
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, info, 0o644); err != nil {
		t.Fatal(err)
	}
	safeBlock := decode[requestInfo](t, info).Proposal.SafeBlock

	got := decode[safeOutput](t, arbot.Run(t, "safe", "-json", "-request-file", path))
	want := safeOutput{
		Safe: safe, ChainID: ethrpc.Mainnet, SafeBlock: safeBlock, Singleton: singleton130,
		Owners: []ethrpc.Address{owner, other}, OwnerCount: big.NewInt(2), Threshold: big.NewInt(1), Nonce: new(big.Int),
		Modules: []ethrpc.Address{}, Guard: guard,
	}
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("safe:\ngot  %s\nwant %s", g, w)
	}

	t.Run("text", func(t *testing.T) {
		text := arbot.Run(t, "safe", "-request-file", path)
		for _, line := range []string{
			`Safe ` + safe.String() + ` on chain 1, as of block \d+`,
			`  Singleton         ` + singleton130.String(),
			`  Threshold         1 of 2 owners`,
			`  Guard             ` + guard.String(),
			`  ` + other.String(),
			`  none`,
		} {
			if !regexp.MustCompile(`(?m)^` + line + `$`).Match(text) {
				t.Errorf("safe: output has no line matching %q:\n%s", line, text)
			}
		}
	})

	t.Run("missing request file", func(t *testing.T) {
		arbot.Fail(t, 2, "safe")
	})

	t.Run("address", func(t *testing.T) {
		got := decode[safeOutput](t, arbot.Run(t, "safe", "-json", "-request-file", path, "-address", second.String()))
		if got.Safe != second || got.SafeBlock != safeBlock || got.Block != 0 || got.Threshold.Int64() != 2 || got.Nonce.Int64() != 1 {
			t.Errorf("safe -address: got %+v, want the second Safe with threshold 2 and nonce 1", got)
		}
		got = decode[safeOutput](t, arbot.Run(t, "safe", "-json", "-request-file", path, "-address", second.String(), "-block", fmt.Sprint(beforeChange)))
		if got.Safe != second || got.Block != beforeChange || got.Threshold.Int64() != 1 || got.Nonce.Int64() != 0 {
			t.Errorf("safe -address -block: got %+v, want the second Safe with threshold 1 and nonce 0", got)
		}
		// An owner has no code, so it isn't a Safe.
		if stderr := arbot.Fail(t, 1, "safe", "-json", "-request-file", path, "-address", owner.String()); !strings.Contains(string(stderr), "it has no code") {
			t.Errorf("safe -address of an owner: got %q, want it refused, since it has no code", stderr)
		}
		if stderr := arbot.Fail(t, 2, "safe", "-request-file", path, "-block", fmt.Sprint(safeBlock+1)); !strings.Contains(string(stderr), "is after the request's Safe block") {
			t.Errorf("safe -block after the Safe block: got %q, want a usage error", stderr)
		}
	})
}

// TestOtherChain runs `arbot safe` and `arbot account` with -chain on the
// Gnosis Chain node, for a request of the Safe on Ethereum Mainnet: they read
// Gnosis Chain as of its last block before the proposal, which has a Safe that
// was set up before the proposal, but not a change of its threshold after it.
// The Gnosis Chain node keeps the states of its recent blocks for that.
func TestOtherChain(t *testing.T) {
	t.Parallel()
	n := e2e.NewTestnet(t, "--prune-history=128")
	owner := ethrpc.Address{0: 0x0e, 19: 5}
	destination := ethrpc.Address{0: 0x5a, 19: 0xf5}
	n.SetBalance(owner, new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil))
	n.SetupSafe(n.Anvil, destination, singleton130, owner)
	r := n.Propose(nil)
	if r.Transaction.ChainID.Uint64() != ethrpc.Mainnet {
		t.Fatalf("Safe transaction is for chain %s, want Ethereum Mainnet", r.Transaction.ChainID)
	}
	n.RPC(nil, "anvil_setStorageAt", destination, ethrpc.Hash{31: 4}, ethrpc.Hash{31: 7})
	n.MineUntil(n.Header(r.Block).Time().Add(time.Minute))
	n.Mainnet.MineUntil(n.Header(r.Block).Time().Add(time.Minute))

	arbot := n.Arbot()
	info := arbot.Run(t, "info", "-json", r.ID.String())
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, info, 0o644); err != nil {
		t.Fatal(err)
	}
	safeBlock := decode[requestInfo](t, info).Proposal.SafeBlock
	gnosisBlock := r.Block - 1

	type otherSafe struct {
		safeOutput
		SafeChainID uint64 `json:"safeChainId"`
	}
	got := decode[otherSafe](t, arbot.Run(t, "safe", "-json", "-chain", "100", "-address", destination.String(), "-request-file", path))
	if got.Safe != destination || got.ChainID != ethrpc.Gnosis || got.SafeChainID != ethrpc.Mainnet || got.SafeBlock != safeBlock ||
		got.Block != gnosisBlock || got.Threshold.Int64() != 1 || len(got.Owners) != 1 || got.Owners[0] != owner {
		t.Errorf("safe -chain 100: got %+v, want %s on Gnosis Chain at block %d, with owner %s and threshold 1", got, destination, gnosisBlock, owner)
	}

	type otherAccount struct {
		ChainID       uint64 `json:"chainId"`
		SafeChainID   uint64 `json:"safeChainId"`
		ProposalBlock uint64 `json:"proposalBlock"`
		Block         uint64 `json:"block"`
		CodeSize      int    `json:"codeSize"`
		Self          bool   `json:"self"`
		Nonce         uint64 `json:"nonce"`
	}
	// The owner sent the setup transaction from its key on Gnosis Chain.
	a := decode[otherAccount](t, arbot.Run(t, "account", "-json", "-chain", "100", "-request-file", path, owner.String()))
	if a.ChainID != ethrpc.Gnosis || a.SafeChainID != ethrpc.Mainnet || a.ProposalBlock != gnosisBlock || a.Block != gnosisBlock || a.CodeSize != 0 || a.Nonce != 1 {
		t.Errorf("account -chain 100 of the owner: got %+v, want an account without code and nonce 1 at block %d", a, gnosisBlock)
	}
	// The Safe's address on Gnosis Chain isn't the Safe of the request.
	a = decode[otherAccount](t, arbot.Run(t, "account", "-json", "-chain", "100", "-request-file", path, r.Transaction.Safe.String()))
	if a.Self || a.CodeSize == 0 {
		t.Errorf("account -chain 100 of the Safe's address: got %+v, want a contract that isn't the Safe itself", a)
	}
	if stderr := arbot.Fail(t, 2, "account", "-chain", "100", "-block", fmt.Sprint(gnosisBlock+1), "-request-file", path, owner.String()); !strings.Contains(string(stderr), "the last block of chain 100 before the proposal time") {
		t.Errorf("account -chain 100 -block after the proposal: got %q, want a usage error", stderr)
	}
}
