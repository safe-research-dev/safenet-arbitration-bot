package e2e_test

import (
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/e2e"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

// linksOutput is the JSON output of `arbot links`.
type linksOutput struct {
	Safe    ethrpc.Address `json:"safe"`
	Address ethrpc.Address `json:"address"`
	Range   struct {
		FromBlock    uint64 `json:"fromBlock"`
		ToBlock      uint64 `json:"toBlock"`
		FromCreation bool   `json:"fromCreation"`
	} `json:"range"`
	History struct {
		Complete bool `json:"complete"`
	} `json:"history"`
	TransfersOut []transferJSON `json:"transfersOut"`
	TransfersIn  []transferJSON `json:"transfersIn"`
	Executions   []struct {
		Nonce  uint64      `json:"nonce"`
		TxHash ethrpc.Hash `json:"txHash"`
		Fields []string    `json:"fields"`
	} `json:"executions"`
	Unchecked    []any `json:"unchecked"`
	Transactions []struct {
		TxHash ethrpc.Hash `json:"txHash"`
		Roles  []string    `json:"roles"`
		Logs   []struct {
			Emitter ethrpc.Address `json:"emitter"`
			Where   []string       `json:"where"`
			Event   string         `json:"event"`
		} `json:"logs"`
	} `json:"transactions"`
}

// TestLinks runs `arbot links` against real Safe 1.3.0 contracts on anvil: the
// Safe sent the fee token to alice and received it and ether from her, and
// executed Safe transactions to alice, with her address in a packed MultiSend
// entry, and to another account.
func TestLinks(t *testing.T) {
	t.Parallel()
	n := e2e.NewTestnet(t)
	r := n.Propose(nil)
	mainnet, a := n.Mainnet, n.Artifacts
	safe, token := r.Transaction.Safe, a.FeeToken
	alice, bob := ethrpc.Address{0: 0xa1, 19: 1}, ethrpc.Address{0: 0xb0, 19: 2}
	ether := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }

	// The Mainnet node only keeps the states of its last 128 blocks, so its blocks
	// are mined up to just before the proposal first.
	mainnet.MineUntil(n.Header(r.Block).Time().Add(-3 * time.Minute))
	n.InstallFeeToken(mainnet)
	out := n.TransferFeeToken(mainnet, safe, alice, ether(1))
	n.TransferFeeToken(mainnet, safe, bob, ether(2))
	tokenIn := n.TransferFeeToken(mainnet, alice, safe, ether(3))
	mainnet.SetBalance(alice, ether(8))
	etherIn := mainnet.Receipt(mainnet.Send(alice, safe, nil, ether(4)))

	owner := ethrpc.Address{0: 0x0e, 19: 1}
	mainnet.SetBalance(owner, ether(100))
	n.SetupSafe(mainnet, safe, a.SafeSingleton, owner)
	exec := func(to ethrpc.Address, data []byte) (*e2e.Receipt, e2e.TxServiceExecution) {
		t.Helper()
		tx := safenet.SafeTransaction{
			ChainID: big.NewInt(ethrpc.Mainnet), Safe: safe, To: to, Value: new(big.Int), Data: data,
			SafeTxGas: new(big.Int), BaseGas: new(big.Int), GasPrice: new(big.Int), Nonce: n.SafeNonce(mainnet, safe),
		}
		receipt := mainnet.Transact(owner, safe, n.ExecCalldata(&tx, owner))
		return receipt, e2e.TxServiceExecution{Transaction: &tx, SafeTxHash: tx.Hash(), TxHash: receipt.TransactionHash, Block: uint64(receipt.BlockNumber)}
	}
	// The service lists the first and the last, and the one between is found by
	// scanning the blocks between them.
	toAlice, listedFirst := exec(alice, nil)
	packed, _ := exec(bob, append([]byte{0}, alice[:]...))
	last, listedLast := exec(bob, []byte("unrelated"))
	service := e2e.NewTxService(t)
	service.ListExecutions(listedFirst, listedLast)
	// A transfer after the proposal, which the evidence must not include.
	mainnet.MineUntil(n.Header(r.Block).Time())
	n.TransferFeeToken(mainnet, safe, alice, ether(5))

	arbot := n.Arbot().WithTxService(t, ethrpc.Mainnet, service.URL)
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, arbot.Run(t, "info", "-json", r.ID.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	safeBlock := decode[requestInfo](t, arbot.Run(t, "info", "-json", r.ID.String())).Proposal.SafeBlock

	// The Safe's account was set up without a transaction, so no creation is known,
	// and the range is the default one, which starts at the first block here.
	got := decode[linksOutput](t, arbot.Run(t, "links", "-json", "-request-file", path, alice.String()))
	transfer := func(receipt *e2e.Receipt, kind string, token *ethrpc.Address, from, to ethrpc.Address, value *big.Int) transferJSON {
		return transferJSON{
			Type: kind, Block: uint64(receipt.BlockNumber), BlockTime: mainnet.Header(uint64(receipt.BlockNumber)).Time(), TxHash: receipt.TransactionHash,
			LogIndex: uint64(receipt.Logs[len(receipt.Logs)-1].LogIndex), Token: token, From: from, To: to, Value: value,
		}
	}
	wantOut := []transferJSON{transfer(out, "erc20", &token, safe, alice, ether(1))}
	wantIn := []transferJSON{transfer(tokenIn, "erc20", &token, alice, safe, ether(3)), transfer(etherIn, "native", nil, alice, safe, ether(4))}
	if got.Safe != safe || got.Address != alice || got.Range.ToBlock != safeBlock || got.Range.FromCreation || !got.History.Complete ||
		!reflect.DeepEqual(got.TransfersOut, wantOut) || !reflect.DeepEqual(got.TransfersIn, wantIn) {
		t.Errorf("links: got %+v, want the range up to block %d, not from the creation, a complete history, and the transfers %+v and %+v", got, safeBlock, wantOut, wantIn)
	}
	if len(got.Executions) != 2 || got.Executions[0].TxHash != toAlice.TransactionHash || !slicesEqual(got.Executions[0].Fields, "to") ||
		got.Executions[1].TxHash != packed.TransactionHash || !slicesEqual(got.Executions[1].Fields, "data") || len(got.Unchecked) != 0 {
		t.Errorf("links: got the executions %+v, want the one to alice, then the one with her address in its data", got.Executions)
	}

	// The transactions read are the executions and the inflows, and the logs that
	// name alice are the fee token's Transfer of her token and the Safe's
	// SafeReceived event of her ether, which have her in a topic.
	type logJSON struct {
		Emitter ethrpc.Address
		Where   []string
		Event   string
	}
	wantTxs := map[ethrpc.Hash]struct {
		roles string
		logs  []logJSON
	}{
		toAlice.TransactionHash: {"execution", nil},
		packed.TransactionHash:  {"execution", nil},
		last.TransactionHash:    {"execution", nil},
		tokenIn.TransactionHash: {"inflow", []logJSON{{token, []string{"topic"}, "Transfer"}}},
		etherIn.TransactionHash: {"inflow", []logJSON{{safe, []string{"topic"}, "SafeReceived"}}},
	}
	if len(got.Transactions) != len(wantTxs) {
		t.Errorf("links: got the transactions %+v, want %d", got.Transactions, len(wantTxs))
	}
	for _, x := range got.Transactions {
		want, ok := wantTxs[x.TxHash]
		var logs []logJSON
		for _, l := range x.Logs {
			logs = append(logs, logJSON{l.Emitter, l.Where, l.Event})
		}
		if !ok || strings.Join(x.Roles, ",") != want.roles || !reflect.DeepEqual(logs, want.logs) {
			t.Errorf("links: got the transaction %+v, want the roles %q and the logs %+v", x, want.roles, want.logs)
		}
	}

	// Another account has no link with the Safe.
	got = decode[linksOutput](t, arbot.Run(t, "links", "-json", "-request-file", path, ethrpc.Address{19: 9}.String()))
	if len(got.TransfersOut)+len(got.TransfersIn)+len(got.Executions) != 0 || len(got.Transactions) != len(wantTxs) {
		t.Errorf("links of an unrelated account: got %+v, want none", got)
	}

	text := string(arbot.Run(t, "links", "-request-file", path, alice.String()))
	for _, want := range []string{"not from the creation of the Safe", "Nonce at block", "to\n", "data\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("links: output has no %q:\n%s", want, text)
		}
	}
}

func slicesEqual(got []string, want ...string) bool { return reflect.DeepEqual(got, want) }
