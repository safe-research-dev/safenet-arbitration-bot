package e2e_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/create"
	"github.com/safe-research/safenet-arbitration-bot/internal/e2e"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
)

// creationOutput is the JSON output of `arbot creation`.
type creationOutput struct {
	ChainID       uint64          `json:"chainId"`
	SafeBlock     uint64          `json:"safeBlock"`
	SafeBlockTime time.Time       `json:"safeBlockTime"`
	Address       ethrpc.Address  `json:"address"`
	CodeSize      int             `json:"codeSize"`
	Status        string          `json:"status"`
	Delegate      *ethrpc.Address `json:"delegate"`
	Reason        string          `json:"reason"`
	Creation      *struct {
		Block     uint64          `json:"block"`
		BlockTime time.Time       `json:"blockTime"`
		TxHash    *ethrpc.Hash    `json:"txHash"`
		Sender    *ethrpc.Address `json:"sender"`
		Deployer  *ethrpc.Address `json:"deployer"`
		Caller    *ethrpc.Address `json:"caller"`
		Method    *string         `json:"method"`
		Source    *string         `json:"source"`
		Reason    string          `json:"reason"`
	} `json:"creation"`
}

// TestCreation runs `arbot creation` against contracts that anvil deployed
// before the proposal, one directly and one through a factory, and an account
// without code. Anvil doesn't serve debug_traceBlockByNumber, so the creation
// through the factory has its block and no transaction, with the reason.
func TestCreation(t *testing.T) {
	t.Parallel()
	mainnet := e2e.StartAnvil(t, ethrpc.Mainnet, "--prune-history=100")
	deployer := ethrpc.Address{0: 0x0e, 19: 1}
	empty := ethrpc.Address{0: 0xa1, 19: 9}
	factory := ethrpc.Address{0: 0xfa, 19: 1}
	// The init code returns the byte 0x01 as the code, and the factory's code
	// creates a contract with its call data as init code.
	initCode := ethrpc.Bytes{0x60, 0x01, 0x60, 0x00, 0x53, 0x60, 0x01, 0x60, 0x00, 0xf3}
	factoryCode := ethrpc.Bytes{0x36, 0x60, 0x00, 0x80, 0x37, 0x36, 0x60, 0x00, 0x80, 0xf0, 0x00}
	mainnet.SetBalance(deployer, new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil))
	// The accounts got their code some blocks after the first block, and the Safe
	// block is some after that.
	mainnet.Mine(5)
	direct := mainnet.Deploy(deployer, initCode)
	// A contract whose code changes after its deployment, and an account that
	// delegates, as an EIP-7702 account does.
	changing := mainnet.Deploy(deployer, initCode)
	mainnet.Mine(2)
	mainnet.RPC(nil, "anvil_setCode", *changing.ContractAddress, ethrpc.Bytes{0x60, 0x02})
	delegating := ethrpc.Address{0: 0xde, 19: 7}
	mainnet.RPC(nil, "anvil_setCode", delegating, ethrpc.Bytes(append([]byte{0xef, 0x01, 0x00}, direct.ContractAddress[:]...)))
	mainnet.Mine(5)
	mainnet.RPC(nil, "anvil_setCode", factory, factoryCode)
	// Anvil estimates too little gas for a call that creates a contract.
	var createTx ethrpc.Hash
	mainnet.RPC(&createTx, "eth_sendTransaction", map[string]any{"from": deployer, "to": factory, "data": initCode, "gas": "0x30d40"})
	viaFactory := mainnet.Receipt(createTx)
	mainnet.Mine(5)
	if direct.ContractAddress == nil {
		t.Fatal("the deployment has no contract address")
	}

	// Arachnid's deployment proxy, which anvil doesn't have, and a call to it.
	arachnid := ethrpc.MustParseAddress("0x4e59b44847b379578588920ca78fbf26c0b4956c")
	arachnidCode, err := hex.DecodeString("7fffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffe03601600081602082378035828234f58015156039578182fd5b8082525050506014600cf3")
	if err != nil {
		t.Fatal(err)
	}
	mainnet.RPC(nil, "anvil_setCode", arachnid, ethrpc.Bytes(arachnidCode))
	salt := ethrpc.Hash{31: 5}
	derivedAddress := create.Address2(arachnid, salt, keccak256.Hash(initCode))
	var proxyTx ethrpc.Hash
	mainnet.RPC(&proxyTx, "eth_sendTransaction", map[string]any{"from": deployer, "to": arachnid, "data": ethrpc.Bytes(append(salt[:len(salt):len(salt)], initCode...)), "gas": "0x30d40"})
	proxied := mainnet.Receipt(proxyTx)
	mainnet.Mine(5)

	arbot := e2e.NewArbot(t, mainnet)
	safeBlock := uint64(mainnet.Header(uint64(proxied.BlockNumber) + 4).Number)
	path := filepath.Join(t.TempDir(), "request.json")
	request := fmt.Sprintf(`{"proposal": {"safeBlock": %d, "transaction": {"chainId": %d, "safe": %q}}}`, safeBlock, ethrpc.Mainnet, empty)
	if err := os.WriteFile(path, []byte(request), 0o644); err != nil {
		t.Fatal(err)
	}
	creation := func(address ethrpc.Address) creationOutput {
		t.Helper()
		got := decode[creationOutput](t, arbot.Run(t, "creation", "-json", "-request-file", path, address.String()))
		if got.ChainID != ethrpc.Mainnet || got.SafeBlock != safeBlock || got.Address != address || !got.SafeBlockTime.Equal(mainnet.Header(safeBlock).Time()) {
			t.Errorf("creation %s: got chain %d, Safe block %d at %s, address %s", address, got.ChainID, got.SafeBlock, got.SafeBlockTime, got.Address)
		}
		return got
	}

	t.Run("receipt", func(t *testing.T) {
		got := creation(*direct.ContractAddress)
		c := got.Creation
		if got.Status != "created" || got.CodeSize != 1 || c == nil || c.Block != uint64(direct.BlockNumber) || !c.BlockTime.Equal(mainnet.Header(c.Block).Time()) {
			t.Fatalf("creation: got %+v, want a creation in block %d of an account with 1 byte of code", got, direct.BlockNumber)
		}
		if c.TxHash == nil || *c.TxHash != direct.TransactionHash || c.Sender == nil || *c.Sender != deployer || c.Deployer == nil || *c.Deployer != deployer ||
			c.Method == nil || *c.Method != "create" || c.Source == nil || *c.Source != "receipt" || c.Reason != "" {
			t.Errorf("creation: got %+v, want the transaction %s from %s, by CREATE, from its receipt", c, direct.TransactionHash, deployer)
		}
		text := arbot.Run(t, "creation", "-request-file", path, direct.ContractAddress.String())
		for _, want := range []string{
			`(?m)^  Created   in block \d+ at \S+, \S+ before the Safe block$`,
			`(?m)^  Transaction  ` + direct.TransactionHash.String() + ` \(receipt\)$`,
			`(?m)^  Deployer     ` + regexp.QuoteMeta(deployer.String()) + ` \(create\)$`,
		} {
			if !regexp.MustCompile(want).Match(text) {
				t.Errorf("creation: output has no line matching %q:\n%s", want, text)
			}
		}
	})

	t.Run("through a factory", func(t *testing.T) {
		// The factory's nonce when it runs decides the address, and anvil's setCode
		// leaves it at 0 or 1.
		var address ethrpc.Address
		for _, nonce := range []uint64{0, 1} {
			if code, err := mainnet.GetCode(t.Context(), create.Address(factory, nonce), ethrpc.BlockNumber(viaFactory.BlockNumber)); err == nil && len(code) > 0 {
				address = create.Address(factory, nonce)
			}
		}
		if address == (ethrpc.Address{}) {
			t.Fatal("the factory created no contract")
		}
		got := creation(address)
		c := got.Creation
		if got.Status != "created" || c == nil || c.Block != uint64(viaFactory.BlockNumber) {
			t.Fatalf("creation: got %+v, want a creation in block %d", got, viaFactory.BlockNumber)
		}
		if c.TxHash != nil || c.Sender != nil || c.Deployer != nil || c.Method != nil || c.Source != nil || c.Reason == "" {
			t.Errorf("creation: got %+v, want no transaction, with the reason that the trace isn't available", c)
		}
		stdout := arbot.Run(t, "creation", "-request-file", path, address.String())
		if !bytes.Contains(stdout, []byte("No transaction found: the trace of block")) {
			t.Errorf("creation: output has no reason:\n%s", stdout)
		}
	})

	t.Run("derived", func(t *testing.T) {
		// Anvil can't trace blocks, so a call to the deterministic deployment proxy
		// shows the creation from its call data. Its caller is the sender.
		got := creation(derivedAddress)
		c := got.Creation
		if got.Status != "created" || c == nil || c.TxHash == nil || *c.TxHash != proxied.TransactionHash || *c.Sender != deployer ||
			*c.Deployer != arachnid || c.Caller == nil || *c.Caller != deployer || *c.Method != "create2" || *c.Source != "derived" || c.Reason != "" {
			t.Errorf("creation: got %+v, want the transaction %s, a CREATE2 by %s, derived", got, proxied.TransactionHash, arachnid)
		}
	})

	t.Run("delegated", func(t *testing.T) {
		got := creation(delegating)
		if got.Status != "delegated" || got.Delegate == nil || *got.Delegate != *direct.ContractAddress || got.Creation != nil || got.Reason == "" {
			t.Errorf("creation: got %+v, want a delegation to %s and no creation", got, direct.ContractAddress)
		}
	})

	t.Run("code changed", func(t *testing.T) {
		got := creation(*changing.ContractAddress)
		if got.Status != "code-changed" || got.Creation != nil || !strings.Contains(got.Reason, "code changed") {
			t.Errorf("creation: got %+v, want code-changed and no creation", got)
		}
	})

	t.Run("no code", func(t *testing.T) {
		got := creation(empty)
		if got.Status != "no-code" || got.CodeSize != 0 || got.Creation != nil {
			t.Errorf("creation: got %+v, want no-code and no creation", got)
		}
	})
}
