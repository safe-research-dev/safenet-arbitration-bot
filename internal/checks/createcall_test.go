package checks

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/create"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// createCallFixture is testdata/createcall.json: the code of CreateCall 1.4.1
// on Ethereum Mainnet, and a call to it that a real Safe transaction made, with
// the contract that it created.
type createCallFixture struct {
	CreateCall     ethrpc.Address `json:"createCall"`
	CreateCallCode ethrpc.Bytes   `json:"createCallCode"`
	Calls          []struct {
		Request string         `json:"request"`
		Data    ethrpc.Bytes   `json:"data"`
		Created ethrpc.Address `json:"created"`
	} `json:"calls"`
}

func loadCreateCallFixture(t *testing.T) *createCallFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/createcall.json")
	if err != nil {
		t.Fatal(err)
	}
	var f createCallFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return &f
}

var (
	callOnly130  = ethrpc.MustParseAddress("0x40A2aCCbd92BCA938b02010E17A5b8929b49130D")
	multiSend141 = ethrpc.MustParseAddress("0x38869bf66a61cF6bDB996A6aE40D5853Fd43B526")
)

// TestCreateCallCodeHash checks the code hash of CreateCall 1.4.1 against the
// code that the fixture recorded from Ethereum Mainnet.
func TestCreateCallCodeHash(t *testing.T) {
	f := loadCreateCallFixture(t)
	if c, ok := isCreateCall(f.CreateCall, f.CreateCallCode); !ok || c.version != "1.4.1" {
		t.Errorf("CreateCall %s: got %+v, %t; want version 1.4.1", f.CreateCall, c, ok)
	}
	if _, ok := isCreateCall(f.CreateCall, append(f.CreateCallCode, 0)); ok {
		t.Error("CreateCall with other code: identified")
	}
}

// TestCreate2Vectors derives the address of the contract that a real call to
// CreateCall 1.4.1 created with CREATE2: the first call of the batch that the
// Safe of request
// 0xcbfadf6b9595bdd5140712ca54bc13921d8ea8b587e9bd2522110b6ca6d2967b executed
// with nonce 24, which created the helper that its proposal calls.
func TestCreate2Vectors(t *testing.T) {
	f := loadCreateCallFixture(t)
	safe := ethrpc.MustParseAddress("0x47623C62f281807D615eeb4A2CEee9d97F9D3C49")
	node := &fakeNode{accounts: map[ethrpc.Address]account{
		safe:         proxy(safeProxy141, singletonOf("1.4.1")),
		f.CreateCall: {code: f.CreateCallCode, nonce: 1},
		callOnly130:  {code: ethrpc.Bytes{0x60, 0x80}},
	}}
	var batch []call
	for _, c := range f.Calls {
		batch = append(batch, call{to: f.CreateCall, value: new(big.Int), data: c.Data, operation: safenet.OperationCall})
	}
	tx := safenet.SafeTransaction{Safe: safe, To: callOnly130, Data: solabi.Call(multiSendSelector, pack(batch...)), Operation: safenet.OperationDelegateCall}
	got, err := Calls(t.Context(), node.dialer(t, testSafeBlock), request(tx))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Calls) != len(f.Calls) {
		t.Fatalf("got %d calls, want %d", len(got.Calls), len(f.Calls))
	}
	for i, c := range got.Calls {
		cr := c.Creates
		if c.To.Contract == nil || *c.To.Contract != (Contract{"CreateCall", "1.4.1"}) {
			t.Errorf("call %d (%s): got account %+v, want CreateCall 1.4.1", i+1, f.Calls[i].Request, c.To)
		}
		if cr == nil || cr.Address != f.Calls[i].Created || cr.Method != "create2" ||
			cr.Deployer != f.CreateCall || cr.Salt == nil || cr.Nonce != nil {
			t.Errorf("call %d (%s): got creation %+v, want %s created by %s with CREATE2", i+1, f.Calls[i].Request, cr, f.Calls[i].Created, f.CreateCall)
			continue
		}
		initCode := c.Function.Args[1].Value.(ethrpc.Bytes)
		if cr.InitCodeHash != keccak256.Hash(initCode) || *cr.Salt != c.Function.Args[2].Value.(ethrpc.Hash) {
			t.Errorf("call %d (%s): got inputs %+v", i+1, f.Calls[i].Request, cr)
		}
	}
	// CREATE2 doesn't depend on the state, so no nonce is read.
	if n := node.reads.Load(); n != 4 {
		t.Errorf("reads: got %d, want the Safe's code and slot 0, and the code of two accounts", n)
	}
}

// TestCreateNonces derives CREATE addresses from the deployers' nonces: the
// Safe's, for a delegate call to CreateCall, and the CreateCall's, for a call,
// each counting the deployments of the calls before it, CREATE2 included. A
// call that sends value reverts, so it deploys nothing.
func TestCreateNonces(t *testing.T) {
	f := loadCreateCallFixture(t)
	safe := ethrpc.Address{0: 0x5a, 19: 0x01}
	other := ethrpc.Address{0: 0xc0, 19: 0x01}
	node := &fakeNode{accounts: map[ethrpc.Address]account{
		safe:         {code: safeProxy141, slot0: proxy(safeProxy141, singletonOf("1.4.1")).slot0, nonce: 5},
		f.CreateCall: {code: f.CreateCallCode, nonce: 1},
		multiSend141: {code: ethrpc.Bytes{0x60, 0x80}},
		// An account at another address with CreateCall's code isn't CreateCall.
		other: {code: f.CreateCallCode, nonce: 9},
	}}
	initCode := ethrpc.Bytes{0x60, 0x00, 0x60, 0x00, 0xf3}
	performCreate := solabi.Call(solabi.Selector("performCreate(uint256,bytes)"), new(big.Int), []byte(initCode))
	salt := ethrpc.Hash{31: 1}
	performCreate2 := solabi.Call(solabi.Selector("performCreate2(uint256,bytes,bytes32)"), new(big.Int), []byte(initCode), salt)
	batch := pack(
		call{to: f.CreateCall, value: new(big.Int), data: performCreate, operation: safenet.OperationDelegateCall},
		call{to: f.CreateCall, value: new(big.Int), data: performCreate2, operation: safenet.OperationCall},
		call{to: f.CreateCall, value: new(big.Int), data: performCreate, operation: safenet.OperationDelegateCall},
		call{to: f.CreateCall, value: new(big.Int), data: performCreate, operation: safenet.OperationCall},
		call{to: other, value: new(big.Int), data: performCreate, operation: safenet.OperationCall},
		call{to: f.CreateCall, value: big.NewInt(1), data: performCreate, operation: safenet.OperationCall},
		call{to: f.CreateCall, value: big.NewInt(1), data: performCreate2, operation: safenet.OperationCall},
		call{to: f.CreateCall, value: big.NewInt(1), data: performCreate, operation: safenet.OperationDelegateCall},
		call{to: f.CreateCall, value: new(big.Int), data: performCreate, operation: safenet.OperationCall},
	)
	tx := safenet.SafeTransaction{Safe: safe, To: multiSend141, Data: solabi.Call(multiSendSelector, batch), Operation: safenet.OperationDelegateCall}
	codeHash := ethrpc.Hash(keccak256.Hash(initCode))
	nonce := func(n uint64) *uint64 { return &n }
	want := []*Creation{
		{Address: create.Address(safe, 5), Method: "create", Deployer: safe, Nonce: nonce(5), InitCodeHash: codeHash},
		{Address: create.Address2(f.CreateCall, salt, codeHash), Method: "create2", Deployer: f.CreateCall, Salt: &salt, InitCodeHash: codeHash},
		{Address: create.Address(safe, 6), Method: "create", Deployer: safe, Nonce: nonce(6), InitCodeHash: codeHash},
		// The CREATE2 call before it incremented CreateCall's nonce.
		{Address: create.Address(f.CreateCall, 2), Method: "create", Deployer: f.CreateCall, Nonce: nonce(2), InitCodeHash: codeHash},
		nil,
		nil,
		nil,
		// The Safe ignores the value of a delegate call.
		{Address: create.Address(safe, 7), Method: "create", Deployer: safe, Nonce: nonce(7), InitCodeHash: codeHash},
		// The calls with value before it didn't deploy.
		{Address: create.Address(f.CreateCall, 3), Method: "create", Deployer: f.CreateCall, Nonce: nonce(3), InitCodeHash: codeHash},
	}
	check := func(name string, got *TransactionCalls, want []*Creation) {
		t.Helper()
		for i, c := range got.Calls {
			g, _ := json.Marshal(c.Creates)
			w, _ := json.Marshal(want[i])
			if string(g) != string(w) {
				t.Errorf("%s: call %d: got creation %s, want %s", name, i+1, g, w)
			}
		}
	}
	got, err := Calls(t.Context(), node.dialer(t, testSafeBlock), request(tx))
	if err != nil {
		t.Fatal(err)
	}
	check("Calls", got, want)

	// A reader that doesn't derive CREATE nonces, such as one of a Safe's earlier
	// transactions, only derives the CREATE2 address.
	client, err := node.dialer(t, testSafeBlock)(t.Context(), ethrpc.Mainnet)
	if err != nil {
		t.Fatal(err)
	}
	r := request(tx)
	got, err = NewCallReader(client, safe, testSafeBlock).Calls(t.Context(), &r.Proposal.Transaction)
	if err != nil {
		t.Fatal(err)
	}
	check("CallReader without nonces", got, []*Creation{nil, want[1], nil, nil, nil, nil, nil, nil, nil})
}

// TestCreateNonceTransientError checks that a nonce that the node fails to
// answer fails the calls, rather than being read as some nonce.
func TestCreateNonceTransientError(t *testing.T) {
	f := loadCreateCallFixture(t)
	safe := ethrpc.Address{0: 0x5a, 19: 0x01}
	node := &fakeNode{
		accounts: map[ethrpc.Address]account{
			safe:         proxy(safeProxy141, singletonOf("1.4.1")),
			f.CreateCall: {code: f.CreateCallCode},
		},
		fail: "eth_getTransactionCount", failStatus: 500,
	}
	data := solabi.Call(solabi.Selector("performCreate(uint256,bytes)"), new(big.Int), []byte{0x00})
	tx := safenet.SafeTransaction{Safe: safe, To: f.CreateCall, Data: data}
	if _, err := Calls(t.Context(), node.dialer(t, testSafeBlock), request(tx)); err == nil || !ethrpc.Transient(err) {
		t.Errorf("Calls with eth_getTransactionCount failing: got error %v, want a transient one", err)
	}
}

func TestCreate2By(t *testing.T) {
	arachnid := ethrpc.MustParseAddress("0x4e59b44847b379578588920ca78fbf26c0b4956c")
	singleton := ethrpc.MustParseAddress("0x914d7Fec6aaC8cd542e72Bca78B30650d45643d7")
	createCall := ethrpc.MustParseAddress("0x7cbB62EaA69F79e6873cD1ecB2392971036cFAa4")
	caller := ethrpc.Address{19: 9}
	salt, initCode := ethrpc.Hash{31: 3}, []byte{0x60, 0x00}
	deploy := append(salt[:len(salt):len(salt)], initCode...)
	perform := solabi.Call(solabi.Selector("performCreate2(uint256,bytes,bytes32)"), new(big.Int), initCode, salt)
	hash := keccak256.Hash(initCode)
	tests := []struct {
		name      string
		to        ethrpc.Address
		operation safenet.Operation
		value     int64
		data      []byte
		deployer  ethrpc.Address
		want      bool
	}{
		{"deployment proxy", arachnid, safenet.OperationCall, 0, deploy, arachnid, true},
		{"deployment proxy with value", arachnid, safenet.OperationCall, 5, deploy, arachnid, true},
		{"singleton factory", singleton, safenet.OperationCall, 0, deploy, singleton, true},
		{"delegate call to the proxy", arachnid, safenet.OperationDelegateCall, 0, deploy, arachnid, false},
		{"data shorter than the salt", arachnid, safenet.OperationCall, 0, deploy[:31], arachnid, false},
		{"CreateCall call", createCall, safenet.OperationCall, 0, perform, createCall, true},
		{"CreateCall delegate call", createCall, safenet.OperationDelegateCall, 0, perform, caller, true},
		{"CreateCall call with value", createCall, safenet.OperationCall, 1, perform, createCall, false},
		{"CreateCall delegate call with value", createCall, safenet.OperationDelegateCall, 1, perform, caller, true},
		{"CreateCall other function", createCall, safenet.OperationCall, 0, solabi.Call(solabi.Selector("performCreate(uint256,bytes)"), new(big.Int), initCode), createCall, false},
		{"another account", caller, safenet.OperationCall, 0, deploy, caller, false},
	}
	for _, test := range tests {
		got := Create2By(caller, test.to, test.operation, big.NewInt(test.value), test.data)
		if (got != nil) != test.want {
			t.Errorf("%s: got %+v, want a creation: %v", test.name, got, test.want)
			continue
		}
		if got != nil && (got.Deployer != test.deployer || got.Method != "create2" || *got.Salt != salt || got.InitCodeHash != hash || got.Address != create.Address2(test.deployer, salt, hash)) {
			t.Errorf("%s: got %+v, want the CREATE2 of %s", test.name, got, test.deployer)
		}
	}
}
