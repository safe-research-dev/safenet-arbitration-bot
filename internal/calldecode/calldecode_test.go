package calldecode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
	"github.com/safe-research/safenet-arbitration-bot/internal/sourcify"
)

const block = ethrpc.BlockNumber(100)

var (
	diamond = ethrpc.Address{0: 0xd1}
	facet   = ethrpc.Address{0: 0xfa}
	plain   = ethrpc.Address{0: 0xc0}
	eoa     = ethrpc.Address{0: 0xe0}
)

// fakeChain serves the code of accounts, and answers facetAddress(bytes4) with
// facets, at block only.
type fakeChain struct {
	t     *testing.T
	codes map[ethrpc.Address]ethrpc.Bytes
	// facets are the facets that diamond returns, by selector, or the error that it
	// answers with.
	facets map[[4]byte]ethrpc.Address
	err    error
	// calls counts the eth_call requests.
	calls int
}

func (c *fakeChain) GetCode(_ context.Context, address ethrpc.Address, b ethrpc.BlockNumber) (ethrpc.Bytes, error) {
	if b != block {
		c.t.Errorf("GetCode at block %d, want %d", b, block)
	}
	return c.codes[address], nil
}

func (c *fakeChain) Call(_ context.Context, call ethrpc.CallRequest, b ethrpc.BlockNumber) (ethrpc.Bytes, error) {
	c.calls++
	if b != block {
		c.t.Errorf("Call at block %d, want %d", b, block)
	}
	if c.err != nil {
		return nil, c.err
	}
	if call.To != diamond || len(call.Data) != 36 || [4]byte(call.Data[:4]) != facetAddressSelector {
		return nil, &ethrpc.Error{Code: 3, Message: "execution reverted"}
	}
	w := solabi.Address(c.facets[[4]byte(call.Data[4:8])])
	return w[:], nil
}

// fakeRepo is a Sourcify repository with the contracts that it verified.
type fakeRepo map[ethrpc.Address]*sourcify.Contract

func (r fakeRepo) URL(_ uint64, address ethrpc.Address, _ ...sourcify.Field) (string, error) {
	return "https://sourcify.test/" + address.String(), nil
}

func (r fakeRepo) Contract(_ context.Context, _ uint64, address ethrpc.Address, _ ...sourcify.Field) (*sourcify.Contract, error) {
	if c, ok := r[address]; ok {
		return c, nil
	}
	return nil, sourcify.ErrNotFound
}

// abi parses a JSON ABI.
func abi(t *testing.T, s string) []solabi.ABIEntry {
	t.Helper()
	var entries []solabi.ABIEntry
	if err := json.Unmarshal([]byte(s), &entries); err != nil {
		t.Fatal(err)
	}
	return entries
}

// verified returns a contract that Sourcify verified with code and the JSON
// ABI.
func verified(t *testing.T, code ethrpc.Bytes, abiJSON string) *sourcify.Contract {
	return &sourcify.Contract{Match: "match", RuntimeMatch: "match", Name: "C.sol:C", ABI: abi(t, abiJSON), RuntimeCode: code}
}

const (
	bridgeABI = `[{"type": "function", "name": "bridge", "stateMutability": "payable", "inputs": [
		{"name": "data", "type": "tuple", "components": [{"name": "receiver", "type": "address"}, {"name": "destinationChainId", "type": "uint256"}]},
		{"name": "callData", "type": "bytes"}
	]}]`
	transferABI = `[{"type": "function", "name": "transfer", "stateMutability": "nonpayable", "inputs": [{"name": "to", "type": "address"}, {"name": "amount", "type": "uint256"}]}]`
)

var (
	diamondCode = ethrpc.Bytes{0x60, 0x01}
	facetCode   = ethrpc.Bytes{0x60, 0x02}
	plainCode   = ethrpc.Bytes{0x60, 0x03}
	bridgeSel   = solabi.Selector("bridge((address,uint256),bytes)")
	transferSel = solabi.Selector("transfer(address,uint256)")
)

// bridgeData is a call to bridge to receiver on chain 1, with call data 0xabcd.
func bridgeData() []byte {
	return solabi.Call(bridgeSel, solabi.Tuple{eoa, uint64(1)}, []byte{0xab, 0xcd})
}

func newChain(t *testing.T) *fakeChain {
	return &fakeChain{
		t:      t,
		codes:  map[ethrpc.Address]ethrpc.Bytes{diamond: diamondCode, facet: facetCode, plain: plainCode},
		facets: map[[4]byte]ethrpc.Address{bridgeSel: facet},
	}
}

func TestDecodeDiamond(t *testing.T) {
	for name, diamondContract := range map[string]*sourcify.Contract{
		"verified with fallback": verified(t, diamondCode, `[{"type": "fallback", "stateMutability": "payable"}]`),
		"unverified":             nil,
	} {
		chain := newChain(t)
		repo := fakeRepo{facet: verified(t, facetCode, bridgeABI)}
		if diamondContract != nil {
			repo[diamond] = diamondContract
		}
		report, err := Decode(t.Context(), chain, repo, 42161, block, diamond, bridgeData())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if report.Facet == nil || report.Facet.Address != facet || report.Facet.Status != sourcify.Verified {
			t.Errorf("%s: facet %+v, want the verified facet %s", name, report.Facet, facet)
		}
		f := report.Function
		if f == nil || f.ABI != Facet || f.Signature != "bridge((address,uint256),bytes)" || f.StateMutability != "payable" || report.Reason != "" {
			t.Fatalf("%s: function %+v, reason %q; want bridge from the facet", name, f, report.Reason)
		}
		got, _ := json.Marshal(f.Args)
		want := `[{"name":"data","type":"(address,uint256)","value":[` +
			`{"name":"receiver","type":"address","value":"` + strings.ToLower(eoa.String()) + `"},` +
			`{"name":"destinationChainId","type":"uint256","value":1}]},` +
			`{"name":"callData","type":"bytes","value":"0xabcd"}]`
		if string(got) != want {
			t.Errorf("%s: args\ngot  %s\nwant %s", name, got, want)
		}
	}
}

func TestDecodeContract(t *testing.T) {
	chain := newChain(t)
	repo := fakeRepo{plain: verified(t, plainCode, transferABI)}
	data := solabi.Call(transferSel, eoa, uint64(5))
	report, err := Decode(t.Context(), chain, repo, 1, block, plain, data)
	if err != nil {
		t.Fatal(err)
	}
	if f := report.Function; f == nil || f.ABI != Contract || f.Name != "transfer" || len(f.Args) != 2 || report.Facet != nil {
		t.Errorf("Decode = %+v, want transfer from the contract's ABI", report)
	}
	if chain.calls != 0 {
		t.Errorf("Decode made %d calls, want none for a function of the contract's ABI", chain.calls)
	}
	if got := report.Selector.String(); got != "0xa9059cbb" {
		t.Errorf("selector %s, want 0xa9059cbb", got)
	}
}

func TestDecodeUnknown(t *testing.T) {
	for name, test := range map[string]struct {
		address ethrpc.Address
		data    []byte
		repo    fakeRepo
		facets  map[[4]byte]ethrpc.Address
		reason  string
		calls   int
	}{
		"no code": {address: eoa, data: bridgeData(), reason: NoCode},
		"no data": {address: plain, data: nil, repo: fakeRepo{plain: verified(t, plainCode, transferABI)}, reason: NoSelector},
		"short":   {address: plain, data: []byte{1, 2, 3}, reason: NoSelector},
		"no fallback": {
			address: plain, data: bridgeData(), repo: fakeRepo{plain: verified(t, plainCode, transferABI)}, reason: NoFunction,
		},
		// A contract that isn't a diamond reverts on facetAddress.
		"unverified": {address: plain, data: bridgeData(), reason: Unverified, calls: 1},
		"zero facet": {
			address: diamond, data: bridgeData(), facets: map[[4]byte]ethrpc.Address{}, reason: Unverified, calls: 1,
		},
		"verified, zero facet": {
			address: diamond, data: bridgeData(), facets: map[[4]byte]ethrpc.Address{},
			repo: fakeRepo{diamond: verified(t, diamondCode, `[{"type": "fallback"}]`)}, reason: NoFunction, calls: 1,
		},
		"unverified facet": {address: diamond, data: bridgeData(), reason: Unverified, calls: 1},
		"facet without the function": {
			address: diamond, data: bridgeData(), repo: fakeRepo{facet: verified(t, facetCode, transferABI)}, reason: NoFunction, calls: 1,
		},
		"facet without code": {
			address: diamond, data: bridgeData(), facets: map[[4]byte]ethrpc.Address{bridgeSel: eoa}, reason: NoCode, calls: 1,
		},
	} {
		chain := newChain(t)
		if test.facets != nil {
			chain.facets = test.facets
		}
		report, err := Decode(t.Context(), chain, test.repo, 1, block, test.address, test.data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if report.Function != nil || report.Reason != test.reason || chain.calls != test.calls {
			t.Errorf("%s: function %+v, reason %q, %d calls; want none, %q, %d calls", name, report.Function, report.Reason, chain.calls, test.reason, test.calls)
		}
	}
}

func TestDecodeInvalidArgs(t *testing.T) {
	chain := newChain(t)
	repo := fakeRepo{plain: verified(t, plainCode, transferABI)}
	data := solabi.Call(transferSel, eoa) // no amount
	report, err := Decode(t.Context(), chain, repo, 1, block, plain, data)
	if err != nil {
		t.Fatal(err)
	}
	if f := report.Function; f == nil || f.Args != nil || f.Error == "" {
		t.Errorf("function %+v, want transfer with an error and no arguments", f)
	}
}

func TestDecodeFails(t *testing.T) {
	// A node that fails to answer facetAddress fails the decoding, rather than
	// leave the facet unknown.
	chain := newChain(t)
	chain.err = &ethrpc.Error{Code: -32000, Message: "missing trie node"}
	if _, err := Decode(t.Context(), chain, fakeRepo{}, 1, block, diamond, bridgeData()); err == nil || !strings.Contains(err.Error(), "facetAddress") {
		t.Errorf("Decode with a failing node: got error %v, want one about facetAddress", err)
	}

	// Sourcify's code must be the contract's code at the block.
	chain = newChain(t)
	repo := fakeRepo{plain: verified(t, ethrpc.Bytes{0xfe}, transferABI)}
	if _, err := Decode(t.Context(), chain, repo, 1, block, plain, solabi.Call(transferSel, eoa, uint64(1))); err == nil {
		t.Error("Decode with other code verified: got no error")
	}

	// Two functions with the same selector make the ABI invalid.
	repo = fakeRepo{plain: verified(t, plainCode, `[
		{"type": "function", "name": "transfer", "inputs": [{"type": "address"}, {"type": "uint256"}]},
		{"type": "function", "name": "transfer", "inputs": [{"type": "address"}, {"type": "uint256"}]}
	]`)}
	if _, err := Decode(t.Context(), newChain(t), repo, 1, block, plain, solabi.Call(transferSel, eoa, uint64(1))); err == nil {
		t.Error("Decode with duplicate selectors: got no error")
	}
}
