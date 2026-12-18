package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/executions"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

func TestLinksErrors(t *testing.T) {
	chain := &historyChain{}
	config, request := historyFiles(t, chain.serve(t), "")
	tests := []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"-request-file", request}, 2, "Usage: arbot links"},
		{[]string{"-request-file", request, "0x1234"}, 2, `address "0x1234"`},
		{[]string{historyAlice.String()}, 2, "-request-file is required"},
		{[]string{"-blocks", "0", "-request-file", request, historyAlice.String()}, 2, "-blocks must be at least 1"},
		// Without a service, the Safe's creation and executions are unknown.
		{[]string{"-request-file", request, historyAlice.String()}, 1, "links needs the Safe Transaction Service of chain 1"},
	}
	for _, test := range tests {
		code, stdout, stderr := runArbot(t, append([]string{"-config", config, "links"}, test.args...)...)
		if code != test.code || stdout != "" || !strings.Contains(stderr, test.stderr) {
			t.Errorf("links %v: got status %d, stdout %q, stderr %q; want %d, no output, and stderr containing %q",
				test.args, code, stdout, stderr, test.code, test.stderr)
		}
	}
}

// The default range is the same as that of arbot transfers, not the whole
// history of the Safe.
func TestLinksDefaultBlocks(t *testing.T) {
	_, _, stderr := runArbot(t, "links", "-h")
	if want := fmt.Sprintf("(default %d)", defaultScanBlocks); !strings.Contains(stderr, "-blocks uint") || !strings.Contains(stderr, want) {
		t.Errorf("links -h: got %q, want -blocks with %s", stderr, want)
	}
}

func TestLinksBlocks(t *testing.T) {
	creation := &executions.Creation{Block: 150}
	tests := []struct {
		name      string
		creation  *executions.Creation
		safeBlock uint64
		blocks    uint64
		want      linksRange
	}{
		{"from the creation", creation, 200, defaultScanBlocks, linksRange{150, 200, true}},
		{"a long history is cut", creation, 300_000, defaultScanBlocks, linksRange{200_001, 300_000, false}},
		{"a larger cap reaches the creation", creation, 300_000, 300_001, linksRange{150, 300_000, true}},
		{"the cap is before it", creation, 200, 100, linksRange{150, 200, true}},
		{"the cap is after it", creation, 200, 20, linksRange{181, 200, false}},
		{"no creation", nil, 200_000, defaultScanBlocks, linksRange{100_001, 200_000, false}},
		{"no creation, short chain", nil, 50, defaultScanBlocks, linksRange{0, 50, false}},
		{"no creation, capped", nil, 200, 10, linksRange{191, 200, false}},
	}
	for _, test := range tests {
		if got := linksBlocks(test.creation, test.safeBlock, test.blocks); got != test.want {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}

// linksTx returns a Safe transaction of the Safe with the nonce n, to to, with
// data.
func linksTx(n int64, to ethrpc.Address, data []byte) *safenet.SafeTransaction {
	return &safenet.SafeTransaction{
		ChainID: big.NewInt(1), Safe: historySafe, To: to, Value: new(big.Int), Data: data,
		SafeTxGas: new(big.Int), BaseGas: new(big.Int), GasPrice: new(big.Int), Nonce: big.NewInt(n),
	}
}

func TestLinks(t *testing.T) {
	// The Safe got its code in block 90. It executed three transactions: one to
	// bob, one to bob that has alice in a packed MultiSend entry, and one to alice.
	// There are transfers between the Safe and alice before the creation, which the
	// range leaves out, and after it, and one between the Safe and bob.
	executionSuccess := solabi.Event("ExecutionSuccess(bytes32,uint256)")
	safeReceived := solabi.Event("SafeReceived(address,uint256)")
	payment := solabi.Uint(new(big.Int))
	service := &historyService{transactions: map[ethrpc.Hash]map[string]any{}}
	// The node only has the state of the Safe block, so the transactions come from
	// the service.
	chain := &historyChain{nonce: big.NewInt(3), stateFrom: 200, codeFrom: 90}
	txs := []*safenet.SafeTransaction{
		linksTx(0, historyBob, nil),
		linksTx(1, historyBob, append([]byte{0}, historyAlice[:]...)),
		linksTx(2, historyAlice, nil),
	}
	for n, tx := range txs {
		block := uint64(100 + 20*n)
		chain.logs = append(chain.logs, ethrpc.Log{
			Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, tx.Hash()}, Data: payment[:],
			BlockNumber: ethrpc.BlockNumber(block), TransactionHash: hashOf(byte(n + 1)),
		})
		listing := listedExecution(tx, hashOf(byte(n+1)), block)
		// The service doesn't list the first, so the scan for it starts at the block
		// where the Safe got its code, which is the creation.
		if n > 0 {
			service.executions = append(service.executions, listing)
		}
		service.transactions[tx.Hash()] = listing
	}
	value := solabi.Uint(big.NewInt(9))
	chain.logs = append(chain.logs,
		transferLog(historySafe, historyAlice, 1, hashOf(10), 50, 0),
		transferLog(historySafe, historyAlice, 2, hashOf(11), 110, 3),
		transferLog(historySafe, historyBob, 3, hashOf(12), 110, 4),
		transferLog(historyAlice, historySafe, 4, hashOf(13), 130, 1),
		transferLog(historyAlice, historySafe, 5, hashOf(14), 95, 0),
		transferLog(historyAlice, historySafe, 6, hashOf(16), 60, 0),
		ethrpc.Log{
			Address: historySafe, Topics: []ethrpc.Hash{safeReceived, solabi.Address(historyAlice)}, Data: value[:],
			BlockNumber: 120, TransactionHash: hashOf(15), LogIndex: 2,
		},
	)
	config, request := historyFiles(t, chain.serve(t), service.serve(t))

	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	var got struct {
		Range struct {
			FromBlock, ToBlock uint64
			FromCreation       bool
		} `json:"range"`
		History struct {
			Complete bool `json:"complete"`
			Creation *struct {
				Block     uint64    `json:"block"`
				BlockTime time.Time `json:"blockTime"`
			} `json:"creation"`
		} `json:"history"`
		TransfersOut []struct {
			Block     uint64    `json:"block"`
			BlockTime time.Time `json:"blockTime"`
			Value     *big.Int  `json:"value"`
		} `json:"transfersOut"`
		TransfersIn []struct {
			Type  string   `json:"type"`
			Block uint64   `json:"block"`
			Value *big.Int `json:"value"`
		} `json:"transfersIn"`
		Executions []struct {
			Nonce  uint64   `json:"nonce"`
			Block  uint64   `json:"block"`
			Fields []string `json:"fields"`
		} `json:"executions"`
		Unchecked []any `json:"unchecked"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if got.Range.FromBlock != 90 || got.Range.ToBlock != 200 || !got.Range.FromCreation || !got.History.Complete || got.History.Creation == nil || got.History.Creation.Block != 90 || !got.History.Creation.BlockTime.Equal(fakeBlockTime(90)) {
		t.Errorf("links: got the range %+v and history %+v, want blocks 90 to 200 from the creation of the Safe, and a complete history", got.Range, got.History)
	}
	// The transfer in block 50 is before the creation.
	if len(got.TransfersOut) != 1 || got.TransfersOut[0].Block != 110 || got.TransfersOut[0].Value.Int64() != 2 || !got.TransfersOut[0].BlockTime.Equal(fakeBlockTime(110)) {
		t.Errorf("links: got the transfers out %+v, want only the one of 2 in block 110, with its time", got.TransfersOut)
	}
	// The ERC-20 transfer in block 95 comes before the native one in block 120.
	if len(got.TransfersIn) != 3 || got.TransfersIn[0].Block != 95 || got.TransfersIn[1].Block != 120 || got.TransfersIn[1].Type != "native" || got.TransfersIn[2].Block != 130 {
		t.Errorf("links: got the transfers in %+v, want those in blocks 95, 120 (native), and 130, not the one in block 60, before the creation", got.TransfersIn)
	}
	// Alice is in the packed data of the second execution, and the target of the
	// third.
	if len(got.Executions) != 2 || got.Executions[0].Nonce != 1 || got.Executions[0].Fields[0] != "data" || got.Executions[1].Nonce != 2 || got.Executions[1].Fields[0] != "to" || len(got.Unchecked) != 0 {
		t.Errorf("links: got the executions %+v, want nonce 1 by its data and nonce 2 by its target", got.Executions)
	}

	// Capped to the last 50 blocks, the range starts after the creation, and the
	// command says so.
	code, stdout, stderr = runArbot(t, "-config", config, "links", "-json", "-blocks", "50", "-request-file", request, historyAlice.String())
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links -blocks: got status %d, %v\n%s", code, err, stderr)
	}
	if got.Range.FromBlock != 151 || got.Range.FromCreation || !strings.Contains(stderr, "not from the creation of the Safe") {
		t.Errorf("links -blocks 50: got the range %+v, stderr %q; want it from block 151, not from the creation, with a warning", got.Range, stderr)
	}

	code, stdout, _ = runArbot(t, "-config", config, "links", "-request-file", request, historyBob.String())
	if code != 0 {
		t.Fatalf("links: got status %d", code)
	}
	matchLines(t, "links", []byte(stdout),
		`^Transfers read in blocks 90 to 200, from the creation of the Safe \(it excludes the earlier blocks, where transfers to its address before it had code are, but includes the creation block, which can have transfers from before the deployment\)$`,
		`^Nonce at block 200: 3 \(complete\)$`,
		`^110 +`+fakeBlockTime(110).Format(time.RFC3339)+` +`+hashOf(12).String()+` +`+historyToken.String()+` +3$`,
		`^0 +100 +`+fakeBlockTime(100).Format(time.RFC3339)+` +`+hashOf(1).String()+` +success +`+historyBob.String()+` +to$`,
	)
}

func TestLinksWriteUnchecked(t *testing.T) {
	report := linksReport{
		Address: historyAlice, Safe: historySafe, History: linksHistory{Nonce: big.NewInt(2)},
		Unchecked: []uncheckedExecution{{TxHash: hashOf(7)}, {TxHash: hashOf(8)}},
	}
	var stdout strings.Builder
	if err := report.write(&env{stdout: &stdout}); err != nil {
		t.Fatal(err)
	}
	// An execution that no source has may name the address, so the output says so.
	want := "2 executions have no known Safe transaction, so they may name the address: " + hashOf(7).String() + ", " + hashOf(8).String()
	if !strings.Contains(stdout.String(), want) {
		t.Errorf("links: got %q, want it to contain %q", stdout.String(), want)
	}
}

func TestLinksUnchecked(t *testing.T) {
	// An execution that the service doesn't list, and that no source has, which may
	// have named alice.
	executionSuccess := solabi.Event("ExecutionSuccess(bytes32,uint256)")
	payment := solabi.Uint(new(big.Int))
	tx := linksTx(0, historyBob, nil)
	chain := &historyChain{nonce: big.NewInt(1), codeFrom: 90, noTransactions: true, logs: []ethrpc.Log{{
		Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, tx.Hash()}, Data: payment[:],
		BlockNumber: 100, TransactionHash: hashOf(1),
	}}}
	config, request := historyFiles(t, chain.serve(t), (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	var got struct {
		Executions []any `json:"executions"`
		Unchecked  []struct {
			SafeTxHash ethrpc.Hash `json:"safeTxHash"`
			TxHash     ethrpc.Hash `json:"txHash"`
			Block      uint64      `json:"block"`
		} `json:"unchecked"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if len(got.Executions) != 0 || len(got.Unchecked) != 1 || got.Unchecked[0].SafeTxHash != tx.Hash() || got.Unchecked[0].TxHash != hashOf(1) || got.Unchecked[0].Block != 100 {
		t.Errorf("links: got %s, want the execution in block 100 unchecked", stdout)
	}
}

func TestLinksFailedAndOwnExecution(t *testing.T) {
	// The Safe executed a transaction that names alice, and it failed, and one that
	// is the request's own Safe transaction, before the proposal. Neither is a
	// prior link, so the output says which they are.
	executionFailure := solabi.Event("ExecutionFailure(bytes32,uint256)")
	executionSuccess := solabi.Event("ExecutionSuccess(bytes32,uint256)")
	payment := solabi.Uint(new(big.Int))
	failed, own := linksTx(0, historyAlice, nil), linksTx(1, historyAlice, nil)
	chain := &historyChain{nonce: big.NewInt(2), stateFrom: 200, codeFrom: 90, logs: []ethrpc.Log{
		{Address: historySafe, Topics: []ethrpc.Hash{executionFailure, failed.Hash()}, Data: payment[:], BlockNumber: 100, TransactionHash: hashOf(1)},
		{Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, own.Hash()}, Data: payment[:], BlockNumber: 110, TransactionHash: hashOf(2)},
	}}
	service := &historyService{
		executions:   []map[string]any{listedExecution(failed, hashOf(1), 100), listedExecution(own, hashOf(2), 110)},
		transactions: map[ethrpc.Hash]map[string]any{failed.Hash(): listedExecution(failed, hashOf(1), 100), own.Hash(): listedExecution(own, hashOf(2), 110)},
	}
	config, request := historyFiles(t, chain.serve(t), service.serve(t))
	data, err := os.ReadFile(request)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"safeBlock": 200,`), fmt.Appendf(nil, `"safeBlock": 200, "safeTxHash": %q,`, own.Hash()), 1)
	if err := os.WriteFile(request, data, 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	var got struct {
		Executions []struct {
			Nonce    uint64 `json:"nonce"`
			Success  bool   `json:"success"`
			Proposal bool   `json:"proposal"`
		} `json:"executions"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if len(got.Executions) != 2 || got.Executions[0].Success || got.Executions[0].Proposal || !got.Executions[1].Success || !got.Executions[1].Proposal {
		t.Errorf("links: got the executions %+v, want nonce 0 failed, and nonce 1 the request's own", got.Executions)
	}
}
