package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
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
		// The service doesn't list the first, so the scan for it starts at the
		// creation.
		if n > 0 {
			service.executions = append(service.executions, listing)
		}
		service.transactions[tx.Hash()] = listing
	}
	value := solabi.Uint(big.NewInt(9))
	// The creation of the Safe has a log with alice in its data, and the second
	// execution one with her in a topic. The second execution also logged a
	// transfer into the Safe from carol, who sends two in another transaction.
	creation := hashOf(20)
	aliceWord := solabi.Address(historyAlice)
	service.creation = &creation
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{
		creation: {
			TransactionHash: creation, BlockNumber: 90, Status: 1, From: historyBob, ContractAddress: &historySafe,
			Logs: []ethrpc.Log{{Address: historyToken, Topics: []ethrpc.Hash{hashOf(99)}, Data: aliceWord[:], LogIndex: 4}},
		},
		hashOf(2): {
			TransactionHash: hashOf(2), BlockNumber: 120, Status: 1, From: historyBob, To: &historySafe,
			Logs: []ethrpc.Log{{Address: historySafe, Topics: []ethrpc.Hash{hashOf(98), solabi.Address(historyAlice)}, LogIndex: 1}},
		},
	}
	chain.logs = append(chain.logs,
		transferLog(historyCarol, historySafe, 7, hashOf(17), 110, 5),
		transferLog(historyCarol, historySafe, 9, hashOf(17), 110, 7),
		transferLog(historyCarol, historySafe, 8, hashOf(2), 120, 6),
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
		Search    struct {
			Read     bool `json:"read"`
			Creation bool `json:"creation"`
		} `json:"search"`
		Transactions []struct {
			TxHash ethrpc.Hash `json:"txHash"`
			Roles  []string    `json:"roles"`
			Logs   []struct {
				LogIndex uint64   `json:"logIndex"`
				Where    []string `json:"where"`
			} `json:"logs"`
		} `json:"transactions"`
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

	if !got.Search.Read || !got.Search.Creation {
		t.Errorf("links: got the search %+v, want it read, with the creation", got.Search)
	}
	// The transactions of the range are the creation, the executions, and the
	// inflows from any sender, but not the one before the creation, in block 60.
	roles := map[ethrpc.Hash]string{}
	for _, x := range got.Transactions {
		roles[x.TxHash] = strings.Join(x.Roles, ",")
	}
	want := map[ethrpc.Hash]string{
		creation: "creation", hashOf(1): "execution", hashOf(2): "execution,inflow", hashOf(3): "execution",
		hashOf(13): "inflow", hashOf(14): "inflow", hashOf(15): "inflow", hashOf(17): "inflow",
	}
	if !reflect.DeepEqual(roles, want) || len(got.Transactions) != len(want) {
		t.Errorf("links: got the transactions %+v, want those with the roles %v", got.Transactions, want)
	}
	for _, x := range got.Transactions {
		var logs []string
		for _, l := range x.Logs {
			logs = append(logs, fmt.Sprintf("%d:%s", l.LogIndex, strings.Join(l.Where, "+")))
		}
		// The log of the creation names alice in its data, and the one of the second
		// execution in a topic, as do the transfers and native currency from her.
		wantLogs := map[ethrpc.Hash][]string{
			creation: {"4:data"}, hashOf(2): {"1:topic"}, hashOf(13): {"1:topic"}, hashOf(14): {"0:topic"}, hashOf(15): {"2:topic"},
		}[x.TxHash]
		if !slices.Equal(logs, wantLogs) {
			t.Errorf("links: got the logs %v of %s, want %v", logs, x.TxHash, wantLogs)
		}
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
	// No transaction of the Safe is in it.
	if len(got.Transactions) != 0 || got.Search.Creation {
		t.Errorf("links -blocks 50: got the transactions %+v and search %+v, want none, and the creation not read", got.Transactions, got.Search)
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

func TestLinksTransactionLimits(t *testing.T) {
	// Carol sends the Safe one more token transfer than links reads the logs of, in
	// as many transactions. alice also got a transfer from the Safe, and the Safe
	// has a creation, which links still reports.
	chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90}
	chain.logs = append(chain.logs, transferLog(historySafe, historyAlice, 7, hashOf(30), 100, 0))
	for i := 0; i <= maxLinkTransactions; i++ {
		hash := ethrpc.Hash{0: 0xbb, 30: byte(i >> 8), 31: byte(i)}
		chain.logs = append(chain.logs, transferLog(historyCarol, historySafe, 1, hash, 100, uint64(i+1)))
	}
	config, request := historyFiles(t, chain.serve(t), (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	var got struct {
		TransfersOut []any `json:"transfersOut"`
		Transactions []any `json:"transactions"`
		Search       struct {
			Read     bool `json:"read"`
			Count    int  `json:"count"`
			Cap      int  `json:"cap"`
			Creation bool `json:"creation"`
		} `json:"search"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if got.Search.Read || got.Search.Creation || got.Search.Count != maxLinkTransactions+1 || got.Search.Cap != maxLinkTransactions || len(got.Transactions) != 0 || len(got.TransfersOut) != 1 {
		t.Errorf("links: got %s, want the search not read, with 1001 transactions against the cap of 1000, and the transfer out", stdout)
	}
	if want := "more than the 1000 that links reads the logs of, so it read none"; !strings.Contains(stderr, want) {
		t.Errorf("links: got stderr %q, want a warning containing %q", stderr, want)
	}
	_, stdout, _ = runArbot(t, "-config", config, "links", "-request-file", request, historyAlice.String())
	matchLines(t, "links", []byte(stdout), `^Transactions not read: 1001, more than the 1000 that links reads\.`)

	// One transaction fewer is read, but a receipt in another block than the one
	// that its transfer was found in fails, as a failure to get an answer.
	chain.logs = chain.logs[2:]
	hash := chain.logs[0].TransactionHash
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{hash: {TransactionHash: hash, BlockNumber: 150, Status: 1, From: historyBob}}
	code, stdout, stderr = runArbot(t, "-config", config, "links", "-request-file", request, historyAlice.String())
	if want := "in block 150, but it was found in block 100"; code != 1 || stdout != "" || !strings.Contains(stderr, want) || !strings.Contains(stderr, "run the command again later") {
		t.Errorf("links: got status %d, stdout %q, stderr %q; want 1, no output, and an error containing %q", code, stdout, stderr, want)
	}
	// A receipt after the Safe block fails whatever block it was found in.
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{hash: {TransactionHash: hash, BlockNumber: 201, Status: 1, From: historyBob}}
	code, stdout, stderr = runArbot(t, "-config", config, "links", "-request-file", request, historyAlice.String())
	if want := "after the Safe block 200"; code != 1 || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("links: got status %d, stdout %q, stderr %q; want 1, no output, and an error containing %q", code, stdout, stderr, want)
	}
}

func TestLinksWriteCreationUnknown(t *testing.T) {
	// Without the creation transaction, the output doesn't say it read it.
	report := linksReport{
		Address: historyAlice, Safe: historySafe, History: linksHistory{Nonce: big.NewInt(0)},
		Search: linksSearch{Read: true, Count: 0, Cap: maxLinkTransactions},
	}
	var stdout strings.Builder
	if err := report.write(&env{stdout: &stdout}); err != nil {
		t.Fatal(err)
	}
	if want := "The creation transaction is unknown or before the range, so its logs weren't read."; !strings.Contains(stdout.String(), want) || strings.Contains(stdout.String(), "the creation, the executions") {
		t.Errorf("links: got %q, want it to say %q", stdout.String(), want)
	}
	report.Search.Creation = true
	stdout.Reset()
	if err := report.write(&env{stdout: &stdout}); err != nil {
		t.Fatal(err)
	}
	if want := "Transactions read: the creation, the executions"; !strings.Contains(stdout.String(), want) {
		t.Errorf("links: got %q, want it to contain %q", stdout.String(), want)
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
		Transactions []struct {
			TxHash   ethrpc.Hash `json:"txHash"`
			Proposal bool        `json:"proposal"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if len(got.Executions) != 2 || got.Executions[0].Success || got.Executions[0].Proposal || !got.Executions[1].Success || !got.Executions[1].Proposal {
		t.Errorf("links: got the executions %+v, want nonce 0 failed, and nonce 1 the request's own", got.Executions)
	}
	// The receipt of the request's own transaction is marked too, so that it isn't
	// read as an independent earlier transaction.
	if len(got.Transactions) != 2 || got.Transactions[0].Proposal || got.Transactions[1].TxHash != hashOf(2) || !got.Transactions[1].Proposal {
		t.Errorf("links: got the transactions %+v, want only the one of nonce 1 marked as the request's own", got.Transactions)
	}
}

func TestLinksInconsistentReceipt(t *testing.T) {
	// A transfer into the Safe from carol, in block 100, which the node's receipt
	// of its transaction doesn't fit: no logs array, another block, the hash of
	// another transaction, or without the transfer's log. Each fails the command as
	// a failure to get an answer, instead of searching no logs.
	hash := hashOf(40)
	log := transferLog(historyCarol, historySafe, 1, hash, 100, 3)
	receipt := func(change func(*ethrpc.Receipt)) ethrpc.Receipt {
		r := ethrpc.Receipt{TransactionHash: hash, BlockNumber: 100, Status: 1, From: historyCarol, To: &historySafe, Logs: []ethrpc.Log{log}}
		change(&r)
		return r
	}
	tests := []struct {
		name   string
		change func(*ethrpc.Receipt)
		want   string
	}{
		{"no logs array", func(r *ethrpc.Receipt) { r.Logs = nil }, "without a logs array"},
		{"another block", func(r *ethrpc.Receipt) { r.BlockNumber = 99 }, "in block 99, but it was found in block 100"},
		{"another transaction", func(r *ethrpc.Receipt) { r.TransactionHash = hashOf(41) }, "not " + hash.String()},
		{"without the log", func(r *ethrpc.Receipt) { r.Logs = []ethrpc.Log{} }, "has no log 3 that is the one it was found by"},
		{"another value at its index", func(r *ethrpc.Receipt) {
			other := log
			other.Data = make([]byte, 32)
			r.Logs = []ethrpc.Log{other}
		}, "has no log 3 that is the one it was found by"},
		{"another sender at its index", func(r *ethrpc.Receipt) {
			other := log
			other.Topics = []ethrpc.Hash{log.Topics[0], solabi.Address(historyBob), log.Topics[2]}
			r.Logs = []ethrpc.Log{other}
		}, "has no log 3 that is the one it was found by"},
		{"another emitter at its index", func(r *ethrpc.Receipt) {
			other := log
			other.Address = historyBob
			r.Logs = []ethrpc.Log{other}
		}, "has no log 3 that is the one it was found by"},
	}
	for _, test := range tests {
		chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90, logs: []ethrpc.Log{log}, exactReceipts: true}
		chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{hash: receipt(test.change)}
		config, request := historyFiles(t, chain.serve(t), (&historyService{}).serve(t))
		code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
		if code != 1 || stdout != "" || !strings.Contains(stderr, test.want) || !strings.Contains(stderr, "run the command again later") {
			t.Errorf("%s: got status %d, stdout %q, stderr %q; want 1, no output, and a retryable error containing %q", test.name, code, stdout, stderr, test.want)
		}
	}
}

func TestLinksProposalSharedTransaction(t *testing.T) {
	// One onchain transaction executes the request's own Safe transaction and then
	// another, as a relayer's batch does. The receipt keeps the marker whichever
	// comes last.
	executionSuccess := solabi.Event("ExecutionSuccess(bytes32,uint256)")
	payment := solabi.Uint(new(big.Int))
	own, other := linksTx(0, historyAlice, nil), linksTx(1, historyAlice, nil)
	chain := &historyChain{nonce: big.NewInt(2), stateFrom: 200, codeFrom: 90, logs: []ethrpc.Log{
		{Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, own.Hash()}, Data: payment[:], BlockNumber: 100, TransactionHash: hashOf(1), LogIndex: 0},
		{Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, other.Hash()}, Data: payment[:], BlockNumber: 100, TransactionHash: hashOf(1), LogIndex: 1},
	}}
	service := &historyService{
		executions:   []map[string]any{listedExecution(own, hashOf(1), 100), listedExecution(other, hashOf(1), 100)},
		transactions: map[ethrpc.Hash]map[string]any{own.Hash(): listedExecution(own, hashOf(1), 100), other.Hash(): listedExecution(other, hashOf(1), 100)},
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
			Proposal bool `json:"proposal"`
		} `json:"executions"`
		Transactions []struct {
			Proposal bool `json:"proposal"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil {
		t.Fatalf("links: got status %d, %v\n%s\n%s", code, err, stdout, stderr)
	}
	if len(got.Executions) != 2 || !got.Executions[0].Proposal || got.Executions[1].Proposal || len(got.Transactions) != 1 || !got.Transactions[0].Proposal {
		t.Errorf("links: got %s, want the first execution the request's own, and the shared transaction marked", stdout)
	}
}

func TestLinksIdenticalLogWithNoncanonicalSenderWord(t *testing.T) {
	// The log that the transfer was found by has bytes before the sender's address
	// in its topic, and the receipt has the same log, so it matches though the
	// topic isn't the canonical padded address.
	hash := hashOf(40)
	log := transferLog(historyCarol, historySafe, 1, hash, 100, 3)
	log.Topics[1][0] = 0xff
	receipt := ethrpc.Receipt{TransactionHash: hash, BlockNumber: 100, Status: 1, From: historyCarol, To: &historySafe, Logs: []ethrpc.Log{log}}
	chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90, logs: []ethrpc.Log{log}, exactReceipts: true, receipts: map[ethrpc.Hash]ethrpc.Receipt{hash: receipt}}
	config, request := historyFiles(t, chain.serve(t), (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	if code != 0 || !strings.Contains(stdout, hash.String()) {
		t.Errorf("links: got status %d, stdout %q, stderr %q; want 0 and the transaction", code, stdout, stderr)
	}
}

func TestLinksExecutionLogLayoutMismatch(t *testing.T) {
	// The execution was found by an event with the Safe transaction hash as a
	// topic, and its receipt has the event with the hash in the data, which is
	// another log, even though it decodes to the same execution.
	executionSuccess := solabi.Event("ExecutionSuccess(bytes32,uint256)")
	payment := solabi.Uint(new(big.Int))
	tx := linksTx(0, historyAlice, nil)
	log := ethrpc.Log{Address: historySafe, Topics: []ethrpc.Hash{executionSuccess, tx.Hash()}, Data: payment[:], BlockNumber: 100, TransactionHash: hashOf(1)}
	changed := log
	changed.Topics = []ethrpc.Hash{executionSuccess}
	txHash := tx.Hash()
	changed.Data = slices.Concat(txHash[:], payment[:])
	receipt := ethrpc.Receipt{TransactionHash: hashOf(1), BlockNumber: 100, Status: 1, From: historyBob, To: &historySafe, Logs: []ethrpc.Log{changed}}
	chain := &historyChain{nonce: big.NewInt(1), stateFrom: 200, codeFrom: 90, logs: []ethrpc.Log{log}, exactReceipts: true, receipts: map[ethrpc.Hash]ethrpc.Receipt{hashOf(1): receipt}}
	service := &historyService{
		executions:   []map[string]any{listedExecution(tx, hashOf(1), 100)},
		transactions: map[ethrpc.Hash]map[string]any{tx.Hash(): listedExecution(tx, hashOf(1), 100)},
	}
	config, request := historyFiles(t, chain.serve(t), service.serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyAlice.String())
	if want := "has no log 0 that is the one it was found by"; code != 1 || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("links: got status %d, stdout %q, stderr %q; want 1, no output, and an error containing %q", code, stdout, stderr, want)
	}
}

// A receipt that has the discovery log at the same height in another block
// corroborates nothing.
func TestLinksRejectReceiptOfAnotherBlockHash(t *testing.T) {
	hash := hashOf(40)
	discovery := transferLog(historyCarol, historySafe, 1, hash, 100, 3)
	discovery.BlockHash = hashOf(55)
	other := discovery
	other.BlockHash = hashOf(56)
	chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90, logs: []ethrpc.Log{discovery}, exactReceipts: true}
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{
		hash: {TransactionHash: hash, BlockNumber: 100, Status: 1, From: historyCarol, To: &historySafe, Logs: []ethrpc.Log{other}},
	}
	config, request := historyFiles(t, chain.serve(t), (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyCarol.String())
	if code == 0 {
		t.Fatalf("accepted discovery/receipt from different block hashes; stdout=%s stderr=%s", stdout, stderr)
	}
}

func TestLinksRejectLogAfterSafeBlock(t *testing.T) { rejectLogOutsideRange(t, 201) }

// A log before the range (the last 100 blocks, from block 101) is as invalid as
// one after the Safe block.
func TestLinksRejectLogBeforeRange(t *testing.T) { rejectLogOutsideRange(t, 50) }

// rejectLogOutsideRange has the node answer the unfiltered scan of inflows with
// a log in block, outside the blocks read, and its receipt.
func rejectLogOutsideRange(t *testing.T, block uint64) {
	hash := hashOf(40)
	outside := transferLog(historyCarol, historySafe, 1, hash, block, 3)
	chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90}
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{
		hash: {TransactionHash: hash, BlockNumber: ethrpc.BlockNumber(block), Status: 1, From: historyCarol, To: &historySafe, Logs: []ethrpc.Log{outside}},
	}
	rpcURL := chain.serve(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req struct {
			ID     uint64
			Method string
			Params []json.RawMessage
		}
		if err := json.Unmarshal(data, &req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "eth_getLogs" {
			var filter ethrpc.LogFilter
			if err := json.Unmarshal(req.Params[0], &filter); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// Only the unfiltered inflow log scan receives the inconsistent result.
			if len(filter.Topics) == 3 && len(filter.Topics[0]) == 1 &&
				filter.Topics[0][0] == outside.Topics[0] &&
				len(filter.Topics[1]) == 0 &&
				len(filter.Topics[2]) == 1 && filter.Topics[2][0] == outside.Topics[2] {
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []ethrpc.Log{outside}})
				return
			}
		}
		resp, err := http.Post(rpcURL, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(server.Close)
	config, request := historyFiles(t, server.URL, (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-blocks", "100", "-request-file", request, historyCarol.String())
	if code == 0 {
		t.Fatalf("accepted a log in block %d; stdout=%s stderr=%s", block, stdout, stderr)
	}
}

// The scan of the transfers out of the Safe to the address is checked against
// its blocks too, not only the one of inflows.
func TestLinksRejectFilteredOutflowAfterSafeBlock(t *testing.T) {
	hash := hashOf(40)
	outside := transferLog(historySafe, historyCarol, 1, hash, 201, 3)
	chain := &historyChain{nonce: big.NewInt(0), codeFrom: 90}
	chain.receipts = map[ethrpc.Hash]ethrpc.Receipt{
		hash: {TransactionHash: hash, BlockNumber: 201, Status: 1, From: historyCarol, To: &historySafe, Logs: []ethrpc.Log{outside}},
	}
	rpcURL := chain.serve(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req struct {
			ID     uint64
			Method string
			Params []json.RawMessage
		}
		if err := json.Unmarshal(data, &req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "eth_getLogs" {
			var filter ethrpc.LogFilter
			if err := json.Unmarshal(req.Params[0], &filter); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// Only the filtered outflow log scan receives the inconsistent result.
			if len(filter.Topics) == 3 && len(filter.Topics[0]) == 1 &&
				filter.Topics[0][0] == outside.Topics[0] &&
				len(filter.Topics[1]) == 1 && filter.Topics[1][0] == outside.Topics[1] &&
				len(filter.Topics[2]) == 1 && filter.Topics[2][0] == outside.Topics[2] {
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []ethrpc.Log{outside}})
				return
			}
		}
		resp, err := http.Post(rpcURL, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(server.Close)
	config, request := historyFiles(t, server.URL, (&historyService{}).serve(t))
	code, stdout, stderr := runArbot(t, "-config", config, "links", "-json", "-request-file", request, historyCarol.String())
	if code == 0 {
		t.Fatalf("accepted filtered outflow outside safeBlock; stdout=%s stderr=%s", stdout, stderr)
	}
}
