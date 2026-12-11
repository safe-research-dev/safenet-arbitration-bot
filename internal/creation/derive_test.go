package creation

import (
	"cmp"
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/create"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/executions"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// The deployers and Safe of the derived tests: the deterministic deployment
// proxy, Safe's singleton factory, the Safe 1.3.0 CreateCall and the 1.4.1
// MultiSend and MultiSendCallOnly.
var (
	arachnid        = ethrpc.MustParseAddress("0x4e59b44847b379578588920ca78fbf26c0b4956c")
	singletonProxy  = ethrpc.MustParseAddress("0x914d7Fec6aaC8cd542e72Bca78B30650d45643d7")
	createCall      = ethrpc.MustParseAddress("0x9b35Af71d77eaf8d7e40252370304687390A1A52")
	multiSend       = ethrpc.MustParseAddress("0x38869bf66a61cF6bDB996A6aE40D5853Fd43B526")
	multiSendCallOn = ethrpc.MustParseAddress("0x9641d764fc13c8B624c04430C7356C1C7C8102e2")
	owner           = ethrpc.MustParseAddress("0x1578ed833d986c1188d1a998aa5fecd418bef5da")
	safe            = ethrpc.MustParseAddress("0xcb39fdd05d9477778ae2aaf457655815fbb9b8e7")
	salt            = ethrpc.Hash{31: 7}
	initCode        = []byte{0x60, 0x01, 0x60, 0x00, 0x53, 0x60, 0x01, 0x60, 0x00, 0xf3}
)

// deployData is the call data of a call to a deterministic deployer: the salt,
// then the init code.
func deployData(salt ethrpc.Hash, initCode []byte) []byte {
	return append(salt[:len(salt):len(salt)], initCode...)
}

// execTransaction is the call data of an execTransaction call that makes the
// call to to, with data, and operation.
func execTransaction(to ethrpc.Address, data []byte, operation uint64) ethrpc.Bytes {
	return solabi.Call(solabi.Selector("execTransaction(address,uint256,bytes,uint8,uint256,uint256,uint256,address,address,bytes)"),
		to, new(big.Int), data, operation, new(big.Int), new(big.Int), new(big.Int), ethrpc.Address{}, ethrpc.Address{}, make([]byte, 65))
}

// batchOf is the call data of a multiSend of the calls of the transactions.
func batchOf(transactions ...[3]any) ethrpc.Bytes {
	var packed []byte
	for _, t := range transactions {
		to, data := t[1].(ethrpc.Address), t[2].([]byte)
		value, length := solabi.Uint(new(big.Int)), solabi.Uint64(uint64(len(data)))
		packed = append(packed, t[0].(byte))
		packed = append(packed, to[:]...)
		packed = append(packed, value[:]...)
		packed = append(packed, length[:]...)
		packed = append(packed, data...)
	}
	return solabi.Call(solabi.Selector("multiSend(bytes)"), packed)
}

// derived is a node with the transactions, each with the input and receipt that
// it is given, whose account is created by none of them and has no trace.
type derivedTx struct {
	to     ethrpc.Address
	input  ethrpc.Bytes
	status int
	logs   []map[string]any
}

func derivedNode(txs ...derivedTx) *node {
	// The Safe is a Safe of a § 2.1 version, and the helpers have their code.
	n := &node{
		receipts: map[ethrpc.Hash]map[string]any{},
		codes:    helperCodes(),
		slot0s:   map[ethrpc.Address]ethrpc.Hash{safe: solabi.Address(singleton130)},
	}
	n.codes[safe] = safeProxy130
	for i, t := range txs {
		h := hash(byte(i + 1))
		to := t.to
		n.txs = append(n.txs, map[string]any{"hash": h, "from": owner, "to": &to, "input": t.input, "value": "0x0"})
		r := receipt(byte(i+1), t.status, nil)
		r["logs"] = t.logs
		n.receipts[h] = r
	}
	return n
}

// successOf is the ExecutionSuccess log of the Safe.
func successOf(safe ethrpc.Address) map[string]any {
	return map[string]any{"address": safe, "topics": []ethrpc.Hash{executions.ExecutionSuccessEvent}, "data": "0x", "blockNumber": ethrpc.BlockNumber(deployed), "transactionHash": hash(1), "logIndex": "0x0"}
}

func TestFindDerived(t *testing.T) {
	factoryTarget := create2(arachnid, salt, initCode)
	safeCreate := solabi.Call(solabi.Selector("performCreate2(uint256,bytes,bytes32)"), new(big.Int), initCode, salt)
	tests := []struct {
		name     string
		tx       derivedTx
		account  ethrpc.Address
		deployer ethrpc.Address
		caller   ethrpc.Address
	}{
		{
			"a Safe's call to the deployment proxy",
			derivedTx{safe, execTransaction(arachnid, deployData(salt, initCode), 0), 1, []map[string]any{successOf(safe)}},
			factoryTarget, arachnid, safe,
		},
		{
			"a direct call to the deployment proxy", derivedTx{arachnid, deployData(salt, initCode), 1, nil},
			factoryTarget, arachnid, owner,
		},
		{
			"Safe's singleton factory", derivedTx{singletonProxy, deployData(salt, initCode), 1, nil},
			create2(singletonProxy, salt, initCode), singletonProxy, owner,
		},
		{
			"a call in a batch",
			derivedTx{safe, execTransaction(multiSend, batchOf(
				[3]any{byte(0), other, []byte{1}}, [3]any{byte(0), arachnid, deployData(salt, initCode)}), 1), 1, []map[string]any{successOf(safe)}},
			factoryTarget, arachnid, safe,
		},
		{
			"a call in a batch of MultiSendCallOnly",
			derivedTx{safe, execTransaction(multiSendCallOn, batchOf([3]any{byte(0), arachnid, deployData(salt, initCode)}), 1), 1, []map[string]any{successOf(safe)}},
			factoryTarget, arachnid, safe,
		},
		{
			"the same call twice in a batch",
			derivedTx{safe, execTransaction(multiSend, batchOf(
				[3]any{byte(0), arachnid, deployData(salt, initCode)}, [3]any{byte(0), arachnid, deployData(salt, initCode)}), 1), 1, []map[string]any{successOf(safe)}},
			factoryTarget, arachnid, safe,
		},
		{
			"a Safe's delegate call to CreateCall",
			derivedTx{safe, execTransaction(createCall, safeCreate, 1), 1, []map[string]any{successOf(safe)}},
			create2(safe, salt, initCode), safe, safe,
		},
		{
			"a Safe's call to CreateCall",
			derivedTx{safe, execTransaction(createCall, safeCreate, 0), 1, []map[string]any{successOf(safe)}},
			create2(createCall, salt, initCode), createCall, safe,
		},
	}
	for _, test := range tests {
		// The block has other transactions, which have no receipts read.
		n := derivedNode(derivedTx{other, ethrpc.Bytes{1}, 1, nil}, test.tx, derivedTx{arachnid, ethrpc.Bytes{1, 2}, 1, nil})
		c, err := Find(t.Context(), n.serve(t), test.account, 150)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if c.TxHash == nil || *c.TxHash != hash(2) || *c.Sender != owner || *c.Deployer != test.deployer || c.Caller == nil || *c.Caller != test.caller ||
			*c.Method != "create2" || *c.Source != SourceDerived || c.Reason != "" {
			t.Errorf("%s: got %+v, want transaction 2 by %s from %s, derived", test.name, c, test.deployer, test.caller)
		}
		// Only the transaction that has the call needs its receipt.
		if n.requests["eth_getTransactionReceipt"] != 1 {
			t.Errorf("%s: got %d receipts, want 1", test.name, n.requests["eth_getTransactionReceipt"])
		}
	}
}

func TestFindDerivedNotBound(t *testing.T) {
	target := create2(arachnid, salt, initCode)
	deploy := deployData(salt, initCode)
	success := []map[string]any{successOf(safe)}
	for name, txs := range map[string][]derivedTx{
		"the transaction reverted":      {{arachnid, deploy, 0, nil}},
		"the Safe logged no success":    {{safe, execTransaction(arachnid, deploy, 0), 1, []map[string]any{}}},
		"another Safe logged success":   {{safe, execTransaction(arachnid, deploy, 0), 1, []map[string]any{successOf(other)}}},
		"another salt":                  {{arachnid, deployData(ethrpc.Hash{31: 8}, initCode), 1, nil}},
		"another init code":             {{arachnid, deployData(salt, []byte{0}), 1, nil}},
		"a delegate call to the proxy":  {{safe, execTransaction(arachnid, deploy, 1), 1, success}},
		"a call to another address":     {{other, deploy, 1, nil}},
		"a short call":                  {{arachnid, deploy[:31], 1, nil}},
		"a delegate call in CallOnly":   {{safe, execTransaction(multiSendCallOn, batchOf([3]any{byte(1), arachnid, deploy}), 1), 1, success}},
		"a call to a MultiSend":         {{safe, execTransaction(multiSend, batchOf([3]any{byte(0), arachnid, deploy}), 0), 1, success}},
		"a call to another MultiSend":   {{safe, execTransaction(other, batchOf([3]any{byte(0), arachnid, deploy}), 1), 1, success}},
		"a nested batch":                {{safe, execTransaction(multiSend, batchOf([3]any{byte(1), multiSend, []byte(batchOf([3]any{byte(0), arachnid, deploy}))}), 1), 1, success}},
		"a deployment, then a revert":   {{arachnid, deploy, 1, nil}, {arachnid, deploy, 0, nil}, {arachnid, deploy, 0, nil}},
		"two transactions that deploy":  {{arachnid, deploy, 1, nil}, {arachnid, deploy, 1, nil}},
		"a transaction of another call": {{safe, execTransaction(arachnid, deploy, 0), 1, success}, {arachnid, deploy, 1, nil}},
	} {
		n := derivedNode(txs...)
		c, err := Find(t.Context(), n.serve(t), target, 150)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// The call with value and the one to another address are no matches, and a
		// single transaction that deploys is bound.
		bound := name == "a deployment, then a revert"
		if bound != (c.TxHash != nil) {
			t.Errorf("%s: got %+v, want bound: %v", name, c, bound)
		}
		if !bound && (c.Source != nil || c.Caller != nil || !strings.Contains(c.Reason, "isn't available")) {
			t.Errorf("%s: got %+v, want no transaction, with the reason", name, c)
		}
	}
}

func TestFindDerivedCallOnly(t *testing.T) {
	// A delegate call in a batch of MultiSendCallOnly isn't made, so it deploys
	// nothing from the Safe, though it would in a MultiSend batch.
	perform := solabi.Call(solabi.Selector("performCreate2(uint256,bytes,bytes32)"), new(big.Int), initCode, salt)
	for to, want := range map[ethrpc.Address]bool{multiSend: true, multiSendCallOn: false} {
		n := derivedNode(derivedTx{safe, execTransaction(to, batchOf([3]any{byte(1), createCall, []byte(perform)}), 1), 1, []map[string]any{successOf(safe)}})
		c, err := Find(t.Context(), n.serve(t), create2(safe, salt, initCode), 150)
		if err != nil || (c.TxHash != nil) != want {
			t.Errorf("batch of %s: got %+v, %v, want bound: %v", to, c, err, want)
		}
	}
}

func TestFindDerivedAfterTrace(t *testing.T) {
	target := create2(arachnid, salt, initCode)
	// An available trace that has no creation of the account settles it: the call
	// data isn't read, and no receipt either.
	n := derivedNode(derivedTx{arachnid, deployData(salt, initCode), 1, nil})
	n.trace = traced(frame("CALL", owner, arachnid, ""))
	c, err := Find(t.Context(), n.serve(t), target, 150)
	if err != nil || c.TxHash != nil || n.requests["eth_getTransactionReceipt"] != 0 {
		t.Errorf("got %+v, %v, requests %v, want no transaction and no receipt", c, err, n.requests)
	}
	// A trace has the caller of the creation: the parent frame's sender.
	n = derivedNode(derivedTx{safe, nil, 1, nil})
	n.trace = traced(frame("CALL", owner, safe, "", frame("CALL", safe, arachnid, "", frame("CREATE2", arachnid, target, ""))))
	c, err = Find(t.Context(), n.serve(t), target, 150)
	if err != nil || c.Source == nil || *c.Source != SourceTrace || c.Caller == nil || *c.Caller != safe || *c.Deployer != arachnid {
		t.Errorf("got %+v, %v, want the creation from the trace, called by the Safe", c, err)
	}
}

// create2 is the address that deployer's CREATE2 with the salt and init code
// has.
func create2(deployer ethrpc.Address, salt ethrpc.Hash, initCode []byte) ethrpc.Address {
	return create.Address2(deployer, salt, keccak256.Hash(initCode))
}

// safeProxy130 is the code of the SafeProxy of Safe 1.3.0, and singleton130 the
// singleton that it delegates to, which § 2.1 identifies as a Safe.
const safeProxy130 = "0x608060405273ffffffffffffffffffffffffffffffffffffffff600054167fa619486e0000000000000000000000000000000000000000000000000000000060003514156050578060005260206000f35b3660008037600080366000845af43d6000803e60008114156070573d6000fd5b3d6000f3fea2646970667358221220d1429297349653a4918076d650332de1a1068c5f3e07c5c82360c277770b955264736f6c63430007060033"

var singleton130 = ethrpc.MustParseAddress("0xd9Db270c1B5E3Bd161E8c8503c55cEABeE709552")

func TestFindDerivedDecoy(t *testing.T) {
	// A contract that fakes ExecutionSuccess isn't a Safe of a § 2.1 version, so
	// its call doesn't bind the transaction, while a real Safe's does.
	call := execTransaction(arachnid, deployData(salt, initCode), 0)
	target := create2(arachnid, salt, initCode)
	for name, test := range map[string]struct {
		code  string
		slot0 ethrpc.Hash
		want  bool
	}{
		"a Safe":                  {safeProxy130, solabi.Address(singleton130), true},
		"a decoy with code":       {"0x6001", ethrpc.Hash{}, false},
		"no code":                 {"0x", ethrpc.Hash{}, false},
		"a proxy of another code": {safeProxy130, solabi.Address(other), false},
	} {
		n := derivedNode(derivedTx{safe, call, 1, []map[string]any{successOf(safe)}})
		n.codes[safe] = test.code
		n.slot0s = map[ethrpc.Address]ethrpc.Hash{safe: test.slot0}
		c, err := Find(t.Context(), n.serve(t), target, 150)
		if err != nil || (c.TxHash != nil) != test.want {
			t.Errorf("%s: got %+v, %v, want bound: %v", name, c, err, test.want)
		}
		if !test.want && n.requests["eth_getTransactionReceipt"] != 0 {
			t.Errorf("%s: got %d receipts, want none for a call that isn't a Safe's", name, n.requests["eth_getTransactionReceipt"])
		}
	}
}

// helperCodes returns the code of the deterministic deployers, CreateCall and
// the MultiSends at the blocks of the tests, as they are on a chain.
func helperCodes() map[ethrpc.Address]string {
	data, err := os.ReadFile("../checks/testdata/createcall.json")
	if err != nil {
		panic(err)
	}
	var fixture struct {
		CreateCallCode ethrpc.Bytes `json:"createCallCode"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		panic(err)
	}
	return map[ethrpc.Address]string{
		arachnid: arachnidCode, singletonProxy: arachnidCode, createCall: fixture.CreateCallCode.String(),
		multiSend: "0x6001", multiSendCallOn: "0x6001",
	}
}

// arachnidCode is the runtime code of the deterministic deployment proxy.
const arachnidCode = "0x7fffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffe03601600081602082378035828234f58015156039578182fd5b8082525050506014600cf3"

func TestFindDerivedHelperRan(t *testing.T) {
	deploy := deployData(salt, initCode)
	perform := solabi.Call(solabi.Selector("performCreate2(uint256,bytes,bytes32)"), new(big.Int), initCode, salt)
	success := []map[string]any{successOf(safe)}
	for name, test := range map[string]struct {
		tx      derivedTx
		account ethrpc.Address
		without ethrpc.Address
		code    string
	}{
		"the proxy has no code":      {derivedTx{arachnid, deploy, 1, nil}, create2(arachnid, salt, initCode), arachnid, ""},
		"the proxy has other code":   {derivedTx{arachnid, deploy, 1, nil}, create2(arachnid, salt, initCode), arachnid, "0x6001"},
		"the singleton factory":      {derivedTx{singletonProxy, deploy, 1, nil}, create2(singletonProxy, salt, initCode), singletonProxy, ""},
		"CreateCall has no code":     {derivedTx{createCall, perform, 1, nil}, create2(createCall, salt, initCode), createCall, ""},
		"CreateCall has other code":  {derivedTx{createCall, perform, 1, nil}, create2(createCall, salt, initCode), createCall, "0x6001"},
		"the MultiSend has no code":  {derivedTx{safe, execTransaction(multiSend, batchOf([3]any{byte(0), arachnid, deploy}), 1), 1, success}, create2(arachnid, salt, initCode), multiSend, ""},
		"the delegate call's target": {derivedTx{safe, execTransaction(createCall, perform, 1), 1, success}, create2(safe, salt, initCode), createCall, ""},
	} {
		n := derivedNode(test.tx)
		n.codes[test.without] = cmp.Or(test.code, "0x")
		c, err := Find(t.Context(), n.serve(t), test.account, 150)
		if err != nil || c.TxHash != nil || !strings.Contains(c.Reason, "didn't have the code") || n.requests["eth_getTransactionReceipt"] != 0 {
			t.Errorf("%s: got %+v, %v, receipts %d; want no transaction, with the reason, and no receipt", name, c, err, n.requests["eth_getTransactionReceipt"])
		}
	}
}

func TestFindDerivedHelperAtTheBlockBefore(t *testing.T) {
	// A helper that has its code at the end of the block but not before it may have
	// been created after the transaction in the block, so the call proves nothing.
	n := derivedNode(derivedTx{arachnid, deployData(salt, initCode), 1, nil})
	n.codesFrom = deployed
	c, err := Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150)
	if err != nil || c.TxHash != nil || !strings.Contains(c.Reason, "didn't have the code") || n.requests["eth_getTransactionReceipt"] != 0 {
		t.Errorf("got %+v, %v, want no transaction, with the reason, and no receipt", c, err)
	}
	n = derivedNode(derivedTx{arachnid, deployData(salt, initCode), 1, nil})
	n.codesFrom = deployed - 1
	if c, err := Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150); err != nil || c.TxHash == nil {
		t.Errorf("a helper with its code at the block before: got %+v, %v, want the transaction", c, err)
	}
}

func TestFindDerivedMissingSender(t *testing.T) {
	n := derivedNode(derivedTx{arachnid, deployData(salt, initCode), 1, nil})
	delete(n.txs[0], "from")
	c, err := Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150)
	invalid(t, "derived source", c, err)
}

func TestFindDerivedReceiptWithoutLogs(t *testing.T) {
	// A Safe's receipt without a logs array proves nothing about its success.
	n := derivedNode(derivedTx{safe, execTransaction(arachnid, deployData(salt, initCode), 0), 1, nil})
	c, err := Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150)
	invalid(t, "receipt without logs", c, err)
}

func TestFindPartialTraceDerived(t *testing.T) {
	// With one creation in the traces that came back, the transaction that the node
	// couldn't trace could have one too: it is only bound through the call data.
	n := derivedNode(derivedTx{factory, nil, 1, nil}, derivedTx{arachnid, deployData(salt, initCode), 1, nil})
	n.trace = []map[string]any{{"txHash": hash(1), "result": frame("CALL", sender, factory, "")}, {"txHash": hash(2), "error": "tracing failed"}}
	c, err := Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150)
	if err != nil || c.Source == nil || *c.Source != SourceDerived {
		t.Errorf("got %+v, %v, want the derived transaction", c, err)
	}
	// Traces that show two creations settle it before the call data is read.
	create := func() map[string]any {
		return frame("CALL", sender, factory, "", frame("CREATE2", factory, create2(arachnid, salt, initCode), ""))
	}
	n = derivedNode(derivedTx{arachnid, deployData(salt, initCode), 1, nil}, derivedTx{factory, nil, 1, nil}, derivedTx{factory, nil, 1, nil})
	n.trace = []map[string]any{
		{"txHash": hash(1), "result": create()}, {"txHash": hash(2), "result": create()}, {"txHash": hash(3), "error": "tracing failed"},
	}
	c, err = Find(t.Context(), n.serve(t), create2(arachnid, salt, initCode), 150)
	if err != nil || c.TxHash != nil || n.requests["eth_getTransactionReceipt"] != 0 {
		t.Errorf("got %+v, %v, receipts %d, want no transaction and no receipt", c, err, n.requests["eth_getTransactionReceipt"])
	}
}
