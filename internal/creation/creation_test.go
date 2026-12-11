package creation

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

var (
	account  = ethrpc.MustParseAddress("0xc000000000000000000000000000000000000001")
	other    = ethrpc.MustParseAddress("0xc000000000000000000000000000000000000002")
	sender   = ethrpc.MustParseAddress("0x5e00000000000000000000000000000000000001")
	factory  = ethrpc.MustParseAddress("0xfa00000000000000000000000000000000000001")
	deployed = uint64(100)
)

func hash(n byte) ethrpc.Hash { return ethrpc.Hash{0: 0xaa, 31: n} }

// node is a node whose account has code from the block deployed on, and whose
// block deployed has the transactions txs, each with its receipt, and, if it
// serves traces, the traces.
type node struct {
	txs      []map[string]any
	receipts map[ethrpc.Hash]map[string]any
	// trace is the answer of debug_traceBlockByNumber, traceError its error
	// instead, and traceStatus an HTTP status that it answers with.
	trace       any
	traceError  map[string]any
	traceStatus int
	requests    map[string]int
	// codes are the code of other accounts, and slot0s the storage slot 0 of
	// accounts, such as the singleton of a Safe proxy.
	codes  map[ethrpc.Address]string
	slot0s map[ethrpc.Address]ethrpc.Hash
	// codesFrom is the first block at which the accounts of codes have their code,
	// or 0 if they always have it.
	codesFrom uint64
	// noTransactionsArray leaves the transactions out of a full block.
	noTransactionsArray bool
	// laterCode is the account's code from the block laterFrom on, if it isn't "".
	laterCode string
	laterFrom uint64
}

func (n *node) serve(t *testing.T) *ethrpc.Client {
	t.Helper()
	n.requests = map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     uint64            `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		n.requests[req.Method]++
		res := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		// The block is the first parameter of the block methods, and the second of
		// eth_getCode.
		var block ethrpc.BlockNumber
		if len(req.Params) > 0 {
			json.Unmarshal(req.Params[0], &block)
		}
		switch req.Method {
		case "eth_chainId":
			res["result"] = "0x1"
		case "eth_getCode":
			var address ethrpc.Address
			json.Unmarshal(req.Params[0], &address)
			json.Unmarshal(req.Params[1], &block)
			res["result"] = "0x"
			if code, ok := n.codes[address]; ok {
				res["result"] = code
				if uint64(block) < n.codesFrom {
					res["result"] = "0x"
				}
			} else if uint64(block) >= deployed {
				res["result"] = "0x6001"
				if n.laterCode != "" && uint64(block) >= n.laterFrom {
					res["result"] = n.laterCode
				}
			}
		case "eth_getStorageAt":
			var address ethrpc.Address
			json.Unmarshal(req.Params[0], &address)
			res["result"] = n.slot0s[address]
		case "eth_getBlockByNumber":
			var full bool
			json.Unmarshal(req.Params[1], &full)
			header := map[string]any{"number": block, "hash": hash(1), "timestamp": ethrpc.Quantity(1000 + uint64(block))}
			if full {
				switch {
				case n.noTransactionsArray:
				case n.txs == nil:
					header["transactions"] = []map[string]any{}
				default:
					header["transactions"] = n.txs
				}
			}
			res["result"] = header
		case "eth_getTransactionReceipt":
			var h ethrpc.Hash
			json.Unmarshal(req.Params[0], &h)
			res["result"] = n.receipts[h]
		case "debug_traceBlockByNumber":
			if n.traceStatus != 0 {
				// httpretry would wait before sending it again.
				w.Header().Set("Retry-After", "0")
				http.Error(w, "<html>refused</html>", n.traceStatus)
				return
			}
			switch {
			case n.traceError != nil:
				res["error"] = n.traceError
			case n.trace != nil:
				res["result"] = n.trace
			default:
				res["error"] = map[string]any{"code": -32601, "message": "the method debug_traceBlockByNumber does not exist/is not available"}
			}
		}
		json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(server.Close)
	eth, err := ethrpc.NewClient(t.Context(), ethrpc.Mainnet, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return eth
}

// tx is a transaction of the block deployed, to to, or with no recipient.
func tx(n byte, to *ethrpc.Address) map[string]any {
	return map[string]any{"hash": hash(n), "from": sender, "to": to, "input": "0x"}
}

// receipt is the receipt of the transaction n, which created contract, if it
// isn't nil.
func receipt(n byte, status int, contract *ethrpc.Address) map[string]any {
	return map[string]any{
		"transactionHash": hash(n), "blockNumber": ethrpc.BlockNumber(deployed), "status": ethrpc.Quantity(status),
		"from": sender, "to": nil, "contractAddress": contract, "logs": []any{},
	}
}

// frame is a callTracer frame.
func frame(typ string, from, to ethrpc.Address, failure string, calls ...map[string]any) map[string]any {
	f := map[string]any{"type": typ, "from": from, "to": to, "input": "0x", "value": "0x0"}
	if failure != "" {
		f["error"] = failure
	}
	if calls != nil {
		f["calls"] = calls
	}
	return f
}

// traced is the answer of debug_traceBlockByNumber for the transactions with
// the frames.
func traced(frames ...map[string]any) []map[string]any {
	var answer []map[string]any
	for i, f := range frames {
		answer = append(answer, map[string]any{"txHash": hash(byte(i + 1)), "result": f})
	}
	return answer
}

func TestFindReceipt(t *testing.T) {
	// The first transaction with no recipient created another contract, the second
	// is a call, and the third created the account.
	n := &node{
		txs: []map[string]any{tx(1, nil), tx(2, &other), tx(3, nil)},
		receipts: map[ethrpc.Hash]map[string]any{
			hash(1): receipt(1, 1, &other),
			hash(3): receipt(3, 1, &account),
		},
	}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil {
		t.Fatal(err)
	}
	if c.Block != deployed || c.BlockTime.Unix() != 1100 || c.TxHash == nil || *c.TxHash != hash(3) || *c.Sender != sender || *c.Deployer != sender ||
		*c.Method != "create" || *c.Source != SourceReceipt || c.Reason != "" {
		t.Errorf("got %+v, want a creation in block 100 by the transaction 3, from the receipt", c)
	}
	// Only a transaction with no recipient needs a receipt, and no trace is read.
	if n.requests["eth_getTransactionReceipt"] != 2 || n.requests["debug_traceBlockByNumber"] != 0 {
		t.Errorf("got requests %v, want 2 receipts and no trace", n.requests)
	}
	// The bisection reads the code of the block before, which has none.
	if c.Block != deployed || n.requests["eth_getCode"] < 2 {
		t.Errorf("got requests %v", n.requests)
	}
}

func TestFindTrace(t *testing.T) {
	// A factory created the account with CREATE2, in a call that the first
	// transaction made, and the second transaction's creation reverted.
	n := &node{
		txs: []map[string]any{tx(1, &factory), tx(2, &factory)},
		trace: traced(
			frame("CALL", sender, factory, "",
				frame("CALL", factory, other, ""),
				frame("CREATE2", factory, account, "")),
			frame("CALL", sender, factory, "", frame("CREATE", factory, account, "execution reverted")),
		),
	}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil {
		t.Fatal(err)
	}
	if c.TxHash == nil || *c.TxHash != hash(1) || *c.Sender != sender || *c.Deployer != factory || *c.Method != "create2" || *c.Source != SourceTrace || c.Reason != "" {
		t.Errorf("got %+v, want a CREATE2 by the factory in transaction 1, from the trace", c)
	}
	// Every transaction with no recipient has a receipt first, and there is none.
	if n.requests["eth_getTransactionReceipt"] != 0 {
		t.Errorf("got requests %v, want no receipts", n.requests)
	}
}

func TestFindTraceFirstMatchIsReceipt(t *testing.T) {
	// A receipt that doesn't name the account leaves the trace to find it.
	n := &node{
		txs:      []map[string]any{tx(1, nil)},
		receipts: map[ethrpc.Hash]map[string]any{hash(1): receipt(1, 1, &other)},
		trace:    traced(frame("CREATE", sender, other, "", frame("CREATE", other, account, ""))),
	}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil {
		t.Fatal(err)
	}
	if c.TxHash == nil || *c.Deployer != other || *c.Method != "create" || *c.Source != SourceTrace {
		t.Errorf("got %+v, want a CREATE by the contract that the transaction created, from the trace", c)
	}
}

func TestFindReverted(t *testing.T) {
	// A creation in a reverted call, or a reverted transaction, or one that failed,
	// didn't create the account, so no transaction is found.
	for name, frames := range map[string][]map[string]any{
		"the frame reverted":       traced(frame("CALL", sender, factory, "", frame("CREATE2", factory, account, "execution reverted"))),
		"a call around it":         traced(frame("CALL", sender, factory, "", frame("CALL", factory, other, "execution reverted", frame("CREATE", other, account, "")))),
		"the transaction reverted": traced(frame("CALL", sender, factory, "execution reverted", frame("CREATE", factory, account, ""))),
		"a call to the account":    traced(frame("CALL", sender, account, "")),
		"another creation":         traced(frame("CALL", sender, factory, "", frame("CREATE", factory, other, ""))),
	} {
		n := &node{txs: make([]map[string]any, len(frames)), trace: frames}
		for i := range n.txs {
			n.txs[i] = tx(byte(i+1), &factory)
		}
		c, err := Find(t.Context(), n.serve(t), account, 150)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.Block != deployed || c.TxHash != nil || c.Sender != nil || c.Deployer != nil || c.Method != nil || c.Source != nil || !strings.Contains(c.Reason, "no transaction of block 100 created the account") {
			t.Errorf("%s: got %+v, want the block and no transaction", name, c)
		}
	}
}

func TestFindUnavailableTrace(t *testing.T) {
	// A node that can't serve the trace, or refuses it, leaves the block, with the
	// reason.
	for name, n := range map[string]*node{
		"method":    {},
		"state":     {traceError: map[string]any{"code": -32000, "message": "missing trie node"}},
		"timed out": {traceError: map[string]any{"code": -32016, "message": "Request timed out"}},
		"HTTP 401":  {traceStatus: http.StatusUnauthorized},
		"HTTP 503":  {traceStatus: http.StatusServiceUnavailable},
		"a transaction": {trace: []map[string]any{
			{"txHash": hash(1), "error": "tracing failed"},
		}},
	} {
		n.txs = []map[string]any{tx(1, &factory)}
		c, err := Find(t.Context(), n.serve(t), account, 150)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.Block != deployed || c.TxHash != nil || c.Reason == "" || strings.Contains(c.Reason, "no transaction of block") {
			t.Errorf("a node with %s: got %+v, want the block, and the reason that the trace isn't available", name, c)
		}
	}
}

func TestFindFailures(t *testing.T) {
	good := traced(frame("CALL", sender, factory, ""))
	// A rate limit, a page that isn't JSON-RPC, and a trace that isn't of the block
	// say nothing about the creation, so they fail.
	for name, n := range map[string]*node{
		"HTTP 429":      {traceStatus: http.StatusTooManyRequests},
		"HTML page":     {traceStatus: http.StatusOK},
		"null result":   {trace: json.RawMessage(`null`)},
		"missing trace": {trace: []any{}},
		"empty object":  {trace: []any{map[string]any{"txHash": hash(1), "result": map[string]any{}}}},
		"other trace":   {trace: []any{map[string]any{"txHash": hash(9), "result": good[0]["result"]}}},
		"no receipt":    {receipts: nil},
	} {
		n.txs = []map[string]any{tx(1, &factory)}
		if name == "no receipt" {
			n.txs = []map[string]any{tx(1, nil)}
		}
		if c, err := Find(t.Context(), n.serve(t), account, 150); err == nil {
			t.Errorf("a node with %s: got %+v, want an error", name, c)
		}
	}
	// A receipt of another transaction or block says nothing about this one.
	for name, r := range map[string]map[string]any{
		"transaction": receipt(2, 1, &account),
		"block": func() map[string]any {
			r := receipt(1, 1, &account)
			r["blockNumber"] = ethrpc.BlockNumber(99)
			return r
		}(),
	} {
		n := &node{txs: []map[string]any{tx(1, nil)}, receipts: map[ethrpc.Hash]map[string]any{hash(1): r}}
		if c, err := Find(t.Context(), n.serve(t), account, 150); err == nil {
			t.Errorf("a receipt of another %s: got %+v, want an error", name, c)
		}
	}
}

func TestFindNoTransactions(t *testing.T) {
	// A block with no transactions, such as the genesis block, has none to find,
	// and isn't traced.
	n := &node{}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil || c.Block != deployed || c.TxHash != nil || c.Reason == "" || n.requests["debug_traceBlockByNumber"] != 0 {
		t.Errorf("got %+v, %v, requests %v", c, err, n.requests)
	}
}

func TestFindNoCodeAtBlock(t *testing.T) {
	n := &node{}
	if c, err := Find(t.Context(), n.serve(t), account, 99); err == nil {
		t.Errorf("got %+v, want an error for an account without code at the block", c)
	}
}

func TestFindFailedReceipt(t *testing.T) {
	// A receipt of a transaction that failed didn't create the account, whatever it
	// names.
	n := &node{txs: []map[string]any{tx(1, nil)}, receipts: map[ethrpc.Hash]map[string]any{hash(1): receipt(1, 0, &account)}}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil || c.TxHash != nil || !strings.Contains(c.Reason, "isn't available") {
		t.Errorf("got %+v, %v, want no transaction, and the reason that the trace isn't available", c, err)
	}
}

func TestFindCodeChanged(t *testing.T) {
	// The account has other code at the Safe block than where it first has code, so
	// the block is the start of an earlier incarnation.
	n := &node{laterCode: "0x6002", laterFrom: 120}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if !errors.Is(err, ErrCodeChanged) || c != nil {
		t.Errorf("got %+v, %v, want ErrCodeChanged", c, err)
	}
	// The same code at both is no change.
	n = &node{laterCode: "0x6001", laterFrom: 120}
	if c, err := Find(t.Context(), n.serve(t), account, 150); err != nil || c.Block != deployed {
		t.Errorf("got %+v, %v, want the block", c, err)
	}
}

func TestDelegate(t *testing.T) {
	code := append([]byte{0xef, 0x01, 0x00}, account[:]...)
	if got, ok := Delegate(code); !ok || got != account {
		t.Errorf("got %s, %v, want the delegate %s", got, ok, account)
	}
	for name, code := range map[string][]byte{
		"empty": nil, "contract": {0x60, 0x01}, "short": code[:22], "long": append(code[:len(code):len(code)], 0),
		"other prefix": append([]byte{0xef, 0x01, 0x01}, account[:]...), "other magic": append([]byte{0xef, 0x00, 0x00}, account[:]...),
	} {
		if got, ok := Delegate(code); ok {
			t.Errorf("%s: got the delegate %s, want none", name, got)
		}
	}
}

func TestFindPreByzantiumReceipt(t *testing.T) {
	// A receipt before Byzantium has a state root and no status, and names the
	// contract that the transaction created, which its sender and nonce commit to.
	r := receipt(1, 0, &account)
	r["root"] = hash(9)
	n := &node{txs: []map[string]any{tx(1, nil)}, receipts: map[ethrpc.Hash]map[string]any{hash(1): r}}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil || c.TxHash == nil || *c.Source != SourceReceipt || *c.Sender != sender {
		t.Errorf("got %+v, %v, want the transaction, from its receipt", c, err)
	}
}

// invalid fails the test unless err is an invalid response of the node, which
// the command reports as a failure to run again, not as an answer.
func invalid(t *testing.T, what string, c *Creation, err error) {
	t.Helper()
	if err == nil || !ethrpc.Transient(err) {
		t.Errorf("%s: got %+v, %v; want an invalid response error", what, c, err)
	}
}

func TestFindIncompleteBlock(t *testing.T) {
	// A full block without its transactions array, or with null, isn't an empty
	// one.
	n := &node{noTransactionsArray: true}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	invalid(t, "no transactions array", c, err)
}

func TestFindSeveralCreations(t *testing.T) {
	// Since EIP-6780, a contract can be created and deleted in one transaction and
	// created again in a later one of the block, so the first creation frame can be
	// a deleted one. With several, no transaction is bound.
	for name, trace := range map[string]any{
		"in two transactions": traced(
			frame("CALL", sender, factory, "", frame("CREATE2", factory, account, "")),
			frame("CALL", sender, factory, "", frame("CREATE2", factory, account, ""))),
		"in one transaction": traced(
			frame("CALL", sender, factory, "", frame("CREATE2", factory, account, ""), frame("CREATE2", factory, account, ""))),
	} {
		n := &node{txs: []map[string]any{tx(1, &factory), tx(2, &factory)}, trace: trace}
		if name == "in one transaction" {
			n.txs = n.txs[:1]
		}
		c, err := Find(t.Context(), n.serve(t), account, 150)
		if err != nil || c.TxHash != nil || c.Source != nil || !strings.Contains(c.Reason, "2 successful creations") {
			t.Errorf("%s: got %+v, %v, want no transaction and the reason", name, c, err)
		}
	}
}

func TestFindInvalidTrace(t *testing.T) {
	create := func() map[string]any { return frame("CREATE2", factory, account, "") }
	noParentFrom := frame("CALL", sender, factory, "", create())
	delete(noParentFrom, "from")
	noTo := create()
	delete(noTo, "to")
	both := traced(frame("CALL", sender, factory, "", create()))
	both[0]["error"] = "tracing failed"
	for name, trace := range map[string]any{
		"a parent frame without from": traced(noParentFrom),
		"a result and an error":       both,
		"a creation without to":       traced(frame("CALL", sender, factory, "", noTo)),
	} {
		n := &node{txs: []map[string]any{tx(1, &factory)}, trace: trace}
		c, err := Find(t.Context(), n.serve(t), account, 150)
		invalid(t, name, c, err)
	}
	// A creation without to that reverted is no creation of the account.
	revertedNoTo := frame("CREATE2", factory, account, "execution reverted")
	delete(revertedNoTo, "to")
	n := &node{txs: []map[string]any{tx(1, &factory)}, trace: traced(frame("CALL", sender, factory, "", revertedNoTo))}
	if c, err := Find(t.Context(), n.serve(t), account, 150); err != nil || c.TxHash != nil {
		t.Errorf("a reverted creation without to: got %+v, %v, want no transaction and no error", c, err)
	}
}

func TestFindMissingSender(t *testing.T) {
	noFrom := func(m map[string]any) map[string]any {
		delete(m, "from")
		return m
	}
	// Each source attributes the creation to the sender of the transaction.
	n := &node{
		txs:      []map[string]any{noFrom(tx(1, nil))},
		receipts: map[ethrpc.Hash]map[string]any{hash(1): receipt(1, 1, &account)},
	}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	invalid(t, "receipt source", c, err)
	n = &node{txs: []map[string]any{noFrom(tx(1, &factory))}, trace: traced(frame("CALL", sender, factory, "", frame("CREATE2", factory, account, "")))}
	c, err = Find(t.Context(), n.serve(t), account, 150)
	invalid(t, "trace source", c, err)
	// A creation frame without its sender isn't a creation by the zero address.
	bad := frame("CREATE2", factory, account, "")
	delete(bad, "from")
	n = &node{txs: []map[string]any{tx(1, &factory)}, trace: traced(frame("CALL", sender, factory, "", bad))}
	c, err = Find(t.Context(), n.serve(t), account, 150)
	invalid(t, "creation frame", c, err)
}

func TestFindIncompleteTraceItem(t *testing.T) {
	// A trace item has a result or an error.
	n := &node{txs: []map[string]any{tx(1, &factory)}, trace: []map[string]any{{"txHash": hash(1)}}}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	invalid(t, "trace item with neither", c, err)
}

func TestFindPartialTraceSeveralCreations(t *testing.T) {
	// The node couldn't trace the third transaction, but the traces that it
	// returned show two creations, so no transaction is bound.
	create := func() map[string]any {
		return frame("CALL", sender, factory, "", frame("CREATE2", factory, account, ""))
	}
	n := &node{txs: []map[string]any{tx(1, &factory), tx(2, &factory), tx(3, &factory)}}
	n.trace = []map[string]any{
		{"txHash": hash(1), "result": create()}, {"txHash": hash(2), "result": create()}, {"txHash": hash(3), "error": "tracing failed"},
	}
	c, err := Find(t.Context(), n.serve(t), account, 150)
	if err != nil || c.TxHash != nil || !strings.Contains(c.Reason, "2 successful creations") {
		t.Errorf("got %+v, %v, want no transaction and the ambiguity", c, err)
	}
	// With one creation in the traces that came back, the third could have one too,
	// so the transaction isn't bound either.
	n = &node{txs: []map[string]any{tx(1, &factory), tx(2, &factory)}}
	n.trace = []map[string]any{{"txHash": hash(1), "result": create()}, {"txHash": hash(2), "error": "tracing failed"}}
	c, err = Find(t.Context(), n.serve(t), account, 150)
	if err != nil || c.TxHash != nil || !strings.Contains(c.Reason, "couldn't trace transaction") {
		t.Errorf("got %+v, %v, want no transaction and the reason", c, err)
	}
}
