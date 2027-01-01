package etherscan

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/sourcify"
)

var address = ethrpc.Address{0: 0xc0, 19: 1}

// serve starts a server that answers every request with body, and returns a
// client for it.
func serve(t *testing.T, status int, contentType, body string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return NewClient(server.URL, "")
}

// result returns the response of a tool call whose result is text.
func result(t *testing.T, text string, isError bool) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
		"content": []any{map[string]string{"type": "text", "text": text}},
		"isError": isError,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// record returns the text of a result with one record.
func record(t *testing.T, fields map[string]string) string {
	t.Helper()
	data, err := json.MarshalIndent(map[string]any{"ok": true, "status": "1", "message": "OK", "result": []any{fields}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const events = "text/event-stream"

func TestContract(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields map[string]string
		want   Contract
	}{
		{
			"single file",
			map[string]string{"SourceCode": "contract C {}\r\n", "ABI": "[]", "ContractName": "C", "CompilerVersion": "v0.4.19"},
			Contract{Name: "C", Compiler: "v0.4.19", Sources: []sourcify.File{{Path: "C.sol", Content: "contract C {}\r\n"}}},
		},
		{
			"vyper",
			map[string]string{"SourceCode": "x: uint256", "ABI": "[]", "ContractName": "C", "CompilerVersion": "vyper:0.3.10"},
			Contract{Name: "C", Compiler: "vyper:0.3.10", Sources: []sourcify.File{{Path: "C.vy", Content: "x: uint256"}}},
		},
		{
			"standard JSON input",
			map[string]string{
				"SourceCode":   "{{\r\n\"language\": \"Solidity\", \"sources\": {\"b/B.sol\": {\"content\": \"b\"}, \"a/A.sol\": {\"content\": \"\"}}}}",
				"ContractName": "B", "ContractFileName": "b/B.sol", "CompilerVersion": "v0.7.6",
			},
			Contract{Name: "b/B.sol:B", Compiler: "v0.7.6", Sources: []sourcify.File{{Path: "a/A.sol"}, {Path: "b/B.sol", Content: "b"}}},
		},
		{
			"files by path, similar match",
			map[string]string{"SourceCode": `{"A.sol": {"content": "a"}}`, "ContractName": "A", "SimilarMatch": "0x1234"},
			Contract{Name: "A", SimilarMatch: "0x1234", Sources: []sourcify.File{{Path: "A.sol", Content: "a"}}},
		},
	} {
		body := result(t, record(t, test.fields), false)
		for name, client := range map[string]*Client{
			"JSON":   serve(t, http.StatusOK, "application/json", body),
			"events": serve(t, http.StatusOK, events, "event: message\ndata: {\"method\": \"notifications/message\"}\n\nevent: message\r\ndata: "+body+"\r\n\r\n"),
		} {
			got, err := client.Contract(t.Context(), ethrpc.Mainnet, address)
			if err != nil {
				t.Errorf("%s, %s: %v", test.name, name, err)
			} else if !reflect.DeepEqual(*got, test.want) {
				t.Errorf("%s, %s:\ngot  %+v\nwant %+v", test.name, name, *got, test.want)
			}
		}
	}
}

func TestContractNotFound(t *testing.T) {
	client := serve(t, http.StatusOK, events, "data: "+result(t, record(t, map[string]string{"SourceCode": "", "ABI": notVerified}), false)+"\n\n")
	if _, err := client.Contract(t.Context(), ethrpc.Mainnet, address); !errors.Is(err, ErrNotFound) {
		t.Errorf("got error %v, want ErrNotFound", err)
	}
}

// TestContractError checks that an error is never read as a contract that isn't
// verified.
func TestContractError(t *testing.T) {
	const json = "application/json"
	for name, client := range map[string]*Client{
		"status":            serve(t, http.StatusInternalServerError, json, "oops"),
		"not JSON":          serve(t, http.StatusOK, "text/html", "<html>"),
		"no events":         serve(t, http.StatusOK, events, ""),
		"JSON-RPC error":    serve(t, http.StatusOK, json, `{"jsonrpc": "2.0", "id": 1, "error": {"code": -32000, "message": "oops"}}`),
		"tool error":        serve(t, http.StatusOK, json, result(t, `{"ok": false, "error": "rate limit"}`, true)),
		"not OK":            serve(t, http.StatusOK, json, result(t, `{"ok": false, "error": "rate limit"}`, false)),
		"text":              serve(t, http.StatusOK, json, result(t, notVerified, false)),
		"no record":         serve(t, http.StatusOK, json, result(t, `{"status": "1", "result": []}`, false)),
		"empty record":      serve(t, http.StatusOK, json, result(t, record(t, nil), false)),
		"no files":          serve(t, http.StatusOK, json, result(t, record(t, map[string]string{"SourceCode": "{{}}"}), false)),
		"file with no text": serve(t, http.StatusOK, json, result(t, record(t, map[string]string{"SourceCode": `{"A.sol": {}}`}), false)),
		"invalid files":     serve(t, http.StatusOK, json, result(t, record(t, map[string]string{"SourceCode": "{oops"}), false)),
	} {
		if got, err := client.Contract(t.Context(), ethrpc.Mainnet, address); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %+v and error %v, want a failure", name, got, err)
		}
	}
}

// TestAPI checks requests to Etherscan's API with a key, which must not be in
// what the client reports.
func TestAPI(t *testing.T) {
	const key = "SECRETKEY"
	verified := record(t, map[string]string{"SourceCode": "contract C {}", "ContractName": "C"})
	for _, test := range []struct {
		name, body string
		files      int
		err        string
	}{
		{"verified", verified, 1, ""},
		{"unverified", record(t, map[string]string{"SourceCode": "", "ABI": notVerified}), 0, ErrNotFound.Error()},
		{"error", `{"status": "0", "message": "NOTOK", "result": "Invalid API Key (#err2)"}`, 0, "Invalid API Key"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if r.Method != http.MethodGet || q.Get("module") != "contract" || q.Get("action") != "getsourcecode" ||
				q.Get("apikey") != key || q.Get("chainid") != "1" || q.Get("address") != address.String() {
				t.Errorf("%s: got request %s %s", test.name, r.Method, r.URL)
			}
			w.Write([]byte(test.body))
		}))
		got, err := NewClient(server.URL, key).Contract(t.Context(), ethrpc.Mainnet, address)
		server.Close()
		if test.err == "" && (err != nil || len(got.Sources) != test.files) {
			t.Errorf("%s: got %+v, %v", test.name, got, err)
		}
		if test.err != "" && (err == nil || !strings.Contains(err.Error(), test.err)) {
			t.Errorf("%s: got error %v, want %q", test.name, err, test.err)
		}
	}

	// A server that is closed can't be reached.
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	client := NewClient(server.URL, key)
	if _, err := client.Contract(t.Context(), ethrpc.Mainnet, address); err == nil || strings.Contains(err.Error(), key) {
		t.Errorf("unreachable: got error %v, want one without the key", err)
	}
	if client := NewClient("", key); client.url != DefaultAPIURL {
		t.Errorf("got default URL %s with a key", client.url)
	}
	if client := NewClient("", ""); client.url != DefaultURL {
		t.Errorf("got default URL %s without a key", client.url)
	}
}

func TestFetch(t *testing.T) {
	var request struct {
		Method string
		Params struct {
			Name      string
			Arguments map[string]string
		}
	}
	body := result(t, record(t, map[string]string{"SourceCode": "contract C {}", "ContractName": "C", "CompilerVersion": "v0.4.19"}), false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		w.Write([]byte(body))
	}))
	defer server.Close()

	lookup, contract, err := Fetch(t.Context(), NewClient(server.URL, ""), 42161, address, ethrpc.Bytes{0x60})
	if err != nil {
		t.Fatal(err)
	}
	if request.Method != "tools/call" || request.Params.Name != "get_contract_source" ||
		request.Params.Arguments["chainid"] != "42161" || request.Params.Arguments["address"] != address.String() {
		t.Errorf("got request %+v", request)
	}
	if s := lookup.Source; lookup.Status != sourcify.Verified || contract == nil || s.Name != "etherscan" || s.URL != server.URL ||
		s.ObservedAt.IsZero() || s.Contract != "C" || !strings.HasPrefix(s.Page, "https://arbiscan.io/address/0x") {
		t.Errorf("got lookup %+v with source %+v", lookup, s)
	}

	// An account without code isn't looked up, since Etherscan says that it isn't
	// verified.
	lookup, contract, err = Fetch(t.Context(), NewClient("http://invalid.test", ""), 1, address, nil)
	if err != nil || lookup.Status != sourcify.NoCode || lookup.Source != nil || contract != nil {
		t.Errorf("no code: got %+v, %+v, %v", lookup, contract, err)
	}
}
