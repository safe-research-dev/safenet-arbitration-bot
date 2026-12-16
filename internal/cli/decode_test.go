package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// serveSourcify starts a fake Sourcify server that verified the contracts with
// the given code and JSON ABI on Ethereum Mainnet, and returns its base URL.
func serveSourcify(t *testing.T, contracts map[ethrpc.Address][2]string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for address, c := range contracts {
			if r.URL.Path == "/server/v2/contract/1/"+address.String() {
				fmt.Fprintf(w, `{"match": "match", "runtimeMatch": "match", "verifiedAt": "2026-01-01T00:00:00Z",
					"compilation": {"fullyQualifiedName": "C.sol:C", "compilerVersion": "0.8.17"},
					"runtimeBytecode": {"onchainBytecode": %q}, "abi": %s}`, c[0], c[1])
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"match": null}`)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/server"
}

func TestDecode(t *testing.T) {
	diamond := ethrpc.Address{0: 0xd1, 19: 1}
	facet := ethrpc.Address{0: 0xfa, 19: 1}
	receiver := ethrpc.Address{0: 0xe0, 19: 2}
	bridge := solabi.Call(solabi.Selector("bridge((address,uint256),bytes)"), solabi.Tuple{receiver, uint64(1)}, []byte{0xab, 0xcd})

	node := &stateNode{blocks: map[uint64]map[ethrpc.Address]stateAccount{
		stateSafeBlock: {
			stateSafe: safeAccount(1, 0, stateEOA),
			// facetAddress(bytes4) returns the facet for any selector.
			diamond: {code: ethrpc.Bytes{0x60, 0x01}, calls: map[string]ethrpc.Bytes{"cdffacc6": solabi.Encode(facet)}},
			facet:   {code: ethrpc.Bytes{0x60, 0x02}},
		},
	}}
	sourcify := serveSourcify(t, map[ethrpc.Address][2]string{
		diamond: {"0x6001", `[{"type": "fallback", "stateMutability": "payable"}]`},
		facet: {"0x6002", `[{"type": "function", "name": "bridge", "stateMutability": "payable", "inputs": [
			{"name": "data", "type": "tuple", "components": [{"name": "receiver", "type": "address"}, {"name": "destinationChainId", "type": "uint256"}]},
			{"name": "callData", "type": "bytes"}]}]`},
	})
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, fmt.Appendf(nil, `{"rpcs": {"1": %q}, "sourcify": %q}`, node.serve(t), sourcify), 0o644); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(dir, "request.json")
	data := fmt.Appendf(nil, `{"proposal": {"safeBlock": %d, "transaction": {"chainId": 1, "safe": %q, "to": %q, "value": 0, "data": %q,
		"operation": "CALL", "safeTxGas": 0, "baseGas": 0, "gasPrice": 0, "gasToken": %q, "refundReceiver": %q, "nonce": 0}}}`,
		stateSafeBlock, stateSafe, diamond, ethrpc.Bytes(bridge), ethrpc.Address{}, ethrpc.Address{})
	if err := os.WriteFile(request, data, 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runArbot(t, "-config", config, "decode", "-json", "-call", "1", "-request-file", request)
	if code != 0 {
		t.Fatalf("decode -call 1: got status %d, stderr %q", code, stderr)
	}
	var got struct {
		Call  int `json:"call"`
		Facet *struct {
			Address ethrpc.Address `json:"address"`
			Status  string         `json:"status"`
		} `json:"facet"`
		Function *struct {
			ABI       string          `json:"abi"`
			Signature string          `json:"signature"`
			Args      json.RawMessage `json:"args"`
		} `json:"function"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.Call != 1 || got.Facet == nil || got.Facet.Address != facet || got.Facet.Status != "verified" {
		t.Errorf("decode -call 1: got call %d and facet %+v, want call 1 and the verified facet %s", got.Call, got.Facet, facet)
	}
	var args bytes.Buffer
	if f := got.Function; f != nil {
		if err := json.Compact(&args, f.Args); err != nil {
			t.Fatal(err)
		}
	}
	if f := got.Function; f == nil || f.ABI != "facet" || f.Signature != "bridge((address,uint256),bytes)" ||
		!strings.Contains(args.String(), `"name":"receiver","type":"address","value":"`+strings.ToLower(receiver.String())+`"`) {
		t.Errorf("decode -call 1: got function %+v, want bridge to %s from the facet's ABI", got.Function, receiver)
	}

	// The facet's own data decodes with its ABI, as the contract called.
	code, stdout, stderr = runArbot(t, "-config", config, "decode", "-request-file", request, "-data", ethrpc.Bytes(bridge).String(), facet.String())
	if code != 0 {
		t.Fatalf("decode -data: got status %d, stderr %q", code, stderr)
	}
	matchLines(t, "decode -data", []byte(stdout),
		`^  Function  bridge\(\(address,uint256\),bytes\), payable, from the contract's ABI$`,
		`^    receiver  address  (?i)`+receiver.String()+`$`,
		`^  callData  bytes  0xabcd$`)

	for _, args := range [][]string{
		{"-call", "1", "-data", "0x", facet.String()},
		{"-call", "0"},
		{"-call", "3"},
		{"-data", "0x"},
		{facet.String()},
		{"-data", "0xzz", facet.String()},
	} {
		code, _, stderr := runArbot(t, append([]string{"-config", config, "decode", "-request-file", request}, args...)...)
		if code != 2 {
			t.Errorf("decode %v: got status %d, stderr %q; want a usage error", args, code, stderr)
		}
	}
}
