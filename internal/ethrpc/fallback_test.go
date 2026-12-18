package ethrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// missingStateReplies are the errors that nodes answer a pruned block with.
var missingStateReplies = []struct {
	code    int
	message string
}{
	{-32000, "missing trie node 49bdb7b0 (path ) state 0x49bdb7b0 is not available"},
	{-32000, "historical state 9a2c2fe0 is not available"},
	{-32603, "insufficient changesets to revert to block 12"},
	{4444, "pruned history unavailable"},
	{4444, "no data for this block"},
	{27, "Unknown state. First available state is 1"},
	{-32601, "public endpoint only serves recent blocks (last 1024)"},
	{-32011, "block reference is outside the public history window"},
	{-32602, "Archive requests require a personal token"},
}

// prunedNode starts a node that answers every request but eth_chainId with the
// given JSON-RPC error, and counts them.
func prunedNode(t *testing.T, code int, message string) (string, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	url, _ := node(t, "0x1", func(w http.ResponseWriter, id uint64) {
		requests.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	})
	return url, &requests
}

// archiveNode starts a node that answers eth_getCode with 0x6001.
func archiveNode(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	url, _ := node(t, "0x1", func(w http.ResponseWriter, id uint64) {
		requests.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": "0x6001"})
	})
	return url, &requests
}

func TestMissingState(t *testing.T) {
	for _, reply := range missingStateReplies {
		err := &Error{Code: reply.code, Message: reply.message}
		if !MissingState(err) {
			t.Errorf("MissingState(%v) = false, want true", err)
		}
	}
	for _, err := range []error{
		nil,
		errors.New("missing trie node"),
		&Error{Code: -32000, Message: "execution reverted"},
		&Error{Code: -32005, Message: "Limit exceeded: missing trie node"},
		&HTTPError{StatusCode: 503, Body: "historical state is not available"},
	} {
		if MissingState(err) {
			t.Errorf("MissingState(%v) = true, want false", err)
		}
	}
}

func TestMissingStateFallsBack(t *testing.T) {
	for _, reply := range missingStateReplies {
		pruned, prunedRequests := prunedNode(t, reply.code, reply.message)
		archive, archiveRequests := archiveNode(t)
		useRPCList(t, rpcListFor(t, pruned, archive))
		client, err := NewClient(t.Context(), testChainID, "")
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		for range 2 {
			code, err := client.GetCode(t.Context(), Address{}, 7)
			if err != nil || len(code) != 2 {
				t.Fatalf("GetCode after %q: got %x, %v, want the archive node's code", reply.message, code, err)
			}
		}
		// The client stays with the node that has the state.
		if prunedRequests.Load() != 1 || archiveRequests.Load() != 2 {
			t.Errorf("%q: got %d and %d requests, want 1 and 2", reply.message, prunedRequests.Load(), archiveRequests.Load())
		}
	}
}

func TestMissingStateNoNodeLeft(t *testing.T) {
	first, _ := prunedNode(t, -32000, "historical state 9a2c is not available")
	second, _ := prunedNode(t, -32603, "insufficient changesets to revert to block 12")
	wrongChain, _ := node(t, "0x64", func(w http.ResponseWriter, id uint64) { t.Error("request to a node on another chain") })
	useRPCList(t, rpcListFor(t, first, wrongChain, second))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	code, err := client.GetCode(t.Context(), Address{}, 7)
	if err == nil {
		t.Fatalf("GetCode: got %x, want an error", code)
	}
	if !MissingState(err) || Transient(err) || !strings.Contains(err.Error(), "block 7") || !strings.Contains(err.Error(), "archive RPC") {
		t.Errorf("GetCode: got %v, want a missing-state error that names block 7 and says to configure an archive RPC", err)
	}
}

func TestMissingStateConfiguredNodeKeepsError(t *testing.T) {
	configured, configuredRequests := prunedNode(t, -32000, "historical state 9a2c is not available")
	archive, archiveRequests := archiveNode(t)
	useRPCList(t, rpcListFor(t, archive))
	_, err := connect(t, configured).GetCode(t.Context(), Address{}, 7)
	if !MissingState(err) || strings.Contains(err.Error(), "archive RPC") {
		t.Errorf("GetCode: got %v, want the node's own error", err)
	}
	if configuredRequests.Load() != 1 || archiveRequests.Load() != 0 {
		t.Errorf("got %d and %d requests, want 1 and 0: a configured node has no fallback", configuredRequests.Load(), archiveRequests.Load())
	}
}

func TestOtherErrorsDoNotFallBack(t *testing.T) {
	failing, failingRequests := prunedNode(t, -32000, "execution reverted")
	archive, archiveRequests := archiveNode(t)
	useRPCList(t, rpcListFor(t, failing, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !Reverted(err) {
		t.Errorf("GetCode: got %v, want the revert", err)
	}
	if failingRequests.Load() != 1 || archiveRequests.Load() != 0 {
		t.Errorf("got %d and %d requests, want 1 and 0", failingRequests.Load(), archiveRequests.Load())
	}
}

func TestMissingStateConcurrent(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, "historical state 9a2c is not available")
	archive, _ := archiveNode(t)
	useRPCList(t, rpcListFor(t, pruned, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
				t.Errorf("GetCode: got %x, %v", code, err)
			}
		})
	}
	wg.Wait()
}

// A revert reason is the contract's to choose, so a call that reverts with the
// words of a missing-state error doesn't move the client.
func TestRevertIsNotMissingState(t *testing.T) {
	var calls atomic.Int64
	reverting, _ := node(t, "0x1", func(w http.ResponseWriter, id uint64) {
		calls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": 3, "message": "execution reverted: Unknown state", "data": "0x"}})
	})
	pruned, prunedRequests := prunedNode(t, -32000, "missing trie node 49bdb7b0 (path ) state 0x49bdb7b0 is not available")
	useRPCList(t, rpcListFor(t, reverting, pruned))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var out Bytes
	err = client.RawRequest(t.Context(), &out, "eth_call", map[string]any{"to": "0x0000000000000000000000000000000000000001"}, BlockNumber(7))
	if !Reverted(err) || MissingState(err) {
		t.Errorf("eth_call: got %v, want the revert", err)
	}
	if calls.Load() != 1 || prunedRequests.Load() != 0 {
		t.Errorf("got %d and %d requests, want 1 and 0: a revert isn't sent on", calls.Load(), prunedRequests.Load())
	}
}

func TestTraceMissingStateIsNotSentOn(t *testing.T) {
	first, _ := prunedNode(t, -32000, "required historical state unavailable")
	archive, archiveRequests := archiveNode(t)
	useRPCList(t, rpcListFor(t, first, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	err = client.RawRequest(t.Context(), nil, "debug_traceCall", map[string]any{}, BlockNumber(7))
	if !MissingState(err) || archiveRequests.Load() != 0 {
		t.Errorf("debug_traceCall: got %v and %d archive requests, want the node's error and none", err, archiveRequests.Load())
	}
}

// A failed read of old state costs each node one request and one chain check,
// and a later read of the same or an older block asks none of them again.
func TestMissingStateIsRemembered(t *testing.T) {
	var nodes []string
	var requests, checks []*atomic.Int64
	for range 3 {
		var n atomic.Int64
		url, chainChecks := node(t, "0x1", func(w http.ResponseWriter, id uint64) {
			n.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": "historical state 9a2c is not available"}})
		})
		nodes, requests, checks = append(nodes, url), append(requests, &n), append(checks, chainChecks)
	}
	useRPCList(t, rpcListFor(t, nodes...))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, block := range []BlockNumber{7, 7, 5} {
		if _, err := client.GetCode(t.Context(), Address{}, block); !MissingState(err) {
			t.Fatalf("GetCode at %d: got %v, want a missing-state error", block, err)
		}
	}
	for i := range nodes {
		if requests[i].Load() != 1 || checks[i].Load() != 1 {
			t.Errorf("node %d got %d requests and %d chain checks, want 1 and 1", i, requests[i].Load(), checks[i].Load())
		}
	}
	// A newer block may be in a node's state, so it is asked again.
	client.GetCode(t.Context(), Address{}, 9)
	for i := range nodes {
		if requests[i].Load() != 2 || checks[i].Load() != 1 {
			t.Errorf("node %d got %d requests and %d chain checks after a read of a newer block, want 2 and 1", i, requests[i].Load(), checks[i].Load())
		}
	}
}

// readServer starts a node on testChainID that answers each request but
// eth_chainId by reply, which gets the method and the block that it reads, or
// 0, and counts them in requests.
func readServer(t *testing.T, requests *atomic.Int64, reply func(method string, block uint64) map[string]any) (string, *atomic.Int64) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		res := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if req.Method == "eth_chainId" {
			res["result"] = "0x1"
		} else {
			requests.Add(1)
			var block uint64
			for _, p := range req.Params {
				if s, ok := p.(string); ok && strings.HasPrefix(s, "0x") && len(s) < 18 {
					fmt.Sscanf(s, "0x%x", &block)
				}
			}
			for k, v := range reply(req.Method, block) {
				res[k] = v
			}
		}
		json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(server.Close)
	return server.URL, requests
}

const missingStateReply = "historical state 9a2c is not available"

func missing() map[string]any {
	return map[string]any{"error": map[string]any{"code": -32000, "message": missingStateReply}}
}

func answer(method string, block uint64) map[string]any {
	if method == "eth_getBlockByNumber" {
		return map[string]any{"result": map[string]any{"number": fmt.Sprintf("0x%x", block), "hash": "0x" + strings.Repeat("00", 32), "timestamp": "0x1"}}
	}
	return map[string]any{"result": "0x6001"}
}

// A node that lacks one block is asked for the others.
func TestReadsSkipOnlyNodesThatLackTheBlock(t *testing.T) {
	var a, b atomic.Int64
	first, _ := readServer(t, &a, func(method string, block uint64) map[string]any {
		if block == 7 {
			return missing()
		}
		return answer(method, block)
	})
	second, _ := readServer(t, &b, func(method string, block uint64) map[string]any {
		if block == 8 {
			return missing()
		}
		return answer(method, block)
	})
	useRPCList(t, rpcListFor(t, first, second))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, block := range []BlockNumber{7, 8} {
		if code, err := client.GetCode(t.Context(), Address{}, block); err != nil || len(code) != 2 {
			t.Fatalf("GetCode at %d: got %x, %v, want an answer from the node that has it", block, code, err)
		}
	}
}

// A node that lacks the state of a block can still serve its header.
func TestLackIsRememberedPerKind(t *testing.T) {
	var requests atomic.Int64
	only, _ := readServer(t, &requests, func(method string, block uint64) map[string]any {
		if method == "eth_getCode" {
			return missing()
		}
		return answer(method, block)
	})
	useRPCList(t, rpcListFor(t, only))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !MissingState(err) {
		t.Fatalf("GetCode: got %v, want a missing-state error", err)
	}
	if block, err := client.GetBlockByNumber(t.Context(), 7); err != nil || block.Number != 7 {
		t.Errorf("GetBlockByNumber: got %v, %v, want the header", block, err)
	}
}

// A candidate that fails the read leaves the sweep with a transient error.
func TestCandidateReadFailureIsRetryable(t *testing.T) {
	var a, b atomic.Int64
	first, _ := readServer(t, &a, func(method string, block uint64) map[string]any { return missing() })
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method != "eth_chainId" {
			b.Add(1)
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x1"})
	}))
	t.Cleanup(failing.Close)
	useRPCList(t, rpcListFor(t, first, failing.URL))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !Transient(err) {
		t.Fatalf("GetCode: got %v, want the candidate's transient failure", err)
	}
	if b.Load() != 1 {
		t.Errorf("the candidate got %d reads, want 1", b.Load())
	}
}

// A node that serves another chain is checked once. A node that fails to answer
// the check isn't remembered, and a sweep that met one fails transiently, since
// the node may have the state.
func TestChainCheckFailures(t *testing.T) {
	var wrongRequests atomic.Int64
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	wrong, wrongChecks := node(t, "0x64", func(w http.ResponseWriter, id uint64) { wrongRequests.Add(1) })
	var downChecks atomic.Int64
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downChecks.Add(1)
		http.Error(w, "unavailable", http.StatusInternalServerError)
	}))
	t.Cleanup(down.Close)

	useRPCList(t, rpcListFor(t, pruned, wrong))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, block := range []BlockNumber{7, 8} {
		if _, err := client.GetCode(t.Context(), Address{}, block); !MissingState(err) || Transient(err) {
			t.Errorf("GetCode at %d: got %v, want a missing-state error that isn't transient", block, err)
		}
	}
	if wrongChecks.Load() != 1 || wrongRequests.Load() != 0 {
		t.Errorf("a node on another chain got %d checks and %d requests, want 1 and 0", wrongChecks.Load(), wrongRequests.Load())
	}

	useRPCList(t, rpcListFor(t, pruned, down.URL))
	client, err = NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	downChecks.Store(0)
	for _, block := range []BlockNumber{7, 8} {
		if _, err := client.GetCode(t.Context(), Address{}, block); !Transient(err) || MissingState(err) {
			t.Errorf("GetCode at %d: got %v, want a transient error", block, err)
		}
	}
	if downChecks.Load() != 2 {
		t.Errorf("a node that failed its check got %d checks, want 2: one in each sweep", downChecks.Load())
	}
}

// serveChain starts a node whose eth_chainId requests are answered by chain,
// which gets the number of the request, and every other request by reads.
func serveChain(t *testing.T, chain func(n int64, w http.ResponseWriter, id uint64), reads func(w http.ResponseWriter, id uint64)) string {
	t.Helper()
	var checks atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "eth_chainId" {
			chain(checks.Add(1), w, req.ID)
			return
		}
		reads(w, req.ID)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func chainOK(w http.ResponseWriter, id uint64) {
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": "0x1"})
}

func result(w http.ResponseWriter, id uint64, result any) {
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// A node whose chain check fails with a JSON-RPC error is not rejected for
// good: it is a retryable failure, and the node serves once it recovers.
func TestChainCheckJSONRPCErrorIsRetryable(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	flaky := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) {
		if n == 1 {
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "internal error"}})
			return
		}
		chainOK(w, id)
	}, func(w http.ResponseWriter, id uint64) { result(w, id, "0x6001") })
	useRPCList(t, rpcListFor(t, pruned, flaky))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !Transient(err) || MissingState(err) {
		t.Fatalf("GetCode: got %v, want a transient error", err)
	}
	if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
		t.Errorf("GetCode after the node recovered: got %x, %v, want its code", code, err)
	}
}

// A candidate that fails the read, or answers null, doesn't end the sweep.
func TestSweepContinuesPastFailedReads(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	failing := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) { http.Error(w, "unavailable", http.StatusInternalServerError) })
	null := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) { result(w, id, nil) })
	archive, archiveRequests := archiveNode(t)
	useRPCList(t, rpcListFor(t, pruned, failing, null, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
		t.Fatalf("GetCode: got %x, %v, want the archive node's code", code, err)
	}
	if archiveRequests.Load() != 1 {
		t.Errorf("the archive node got %d requests, want 1", archiveRequests.Load())
	}
}

// A null result is no answer, so the sweep fails retryably.
func TestNullResultIsNotAnAnswer(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	null := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) { result(w, id, nil) })
	useRPCList(t, rpcListFor(t, pruned, null))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !Transient(err) {
		t.Errorf("GetCode: got %v, want a transient error", err)
	}
}

// A canceled sweep returns the cancellation, not the archive diagnostic.
func TestSweepPropagatesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	canceling := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) {
		cancel()
		chainOK(w, id)
	}, func(w http.ResponseWriter, id uint64) { result(w, id, "0x6001") })
	useRPCList(t, rpcListFor(t, pruned, canceling))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.GetCode(ctx, Address{}, 7)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "archive RPC") {
		t.Errorf("GetCode: got %v, want the cancellation", err)
	}
}

// A fallback that a remembered pruning answer triggers is a sweep like any
// other: a candidate that fails the read, or answers null, doesn't end it.
func TestSweepFromRememberedPruning(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	var reads atomic.Int64
	flaky := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) {
			if reads.Add(1) == 1 {
				http.Error(w, "unavailable", http.StatusInternalServerError)
				return
			}
			result(w, id, nil)
		})
	var lastReads atomic.Int64
	last := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) {
			if lastReads.Add(1) == 1 {
				http.Error(w, "unavailable", http.StatusInternalServerError)
				return
			}
			result(w, id, "0x6001")
		})
	useRPCList(t, rpcListFor(t, pruned, flaky, last))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	// The first read fails: the start node lacks block 8, both candidates fail to
	// answer.
	if _, err := client.GetCode(t.Context(), Address{}, 8); !Transient(err) {
		t.Fatalf("first GetCode: got %v, want a transient error", err)
	}
	// The second skips the start node, which it remembers lacking the block.
	if code, err := client.GetCode(t.Context(), Address{}, 8); err != nil || len(code) != 2 {
		t.Errorf("second GetCode: got %x, %v, want the code from the last node", code, err)
	}
}

// A candidate whose chain ID is null isn't on another chain: it is an invalid
// response, which isn't remembered.
func TestNullChainIDIsRetryable(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	nullThenOK := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) {
		if n == 1 {
			result(w, id, nil)
			return
		}
		chainOK(w, id)
	}, func(w http.ResponseWriter, id uint64) { result(w, id, "0x6001") })
	useRPCList(t, rpcListFor(t, pruned, nullThenOK))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.GetCode(t.Context(), Address{}, 7); !Transient(err) {
		t.Fatalf("first GetCode: got %v, want a transient error", err)
	}
	if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
		t.Errorf("second GetCode: got %x, %v, want the node's code once it answers", code, err)
	}
}

// A result that doesn't decode is an invalid response: the sweep goes on, and
// the read gets the next node's answer.
func TestResultDecodeErrorContinuesSweep(t *testing.T) {
	pruned, _ := prunedNode(t, -32000, missingStateReply)
	garbled := serveChain(t, func(n int64, w http.ResponseWriter, id uint64) { chainOK(w, id) },
		func(w http.ResponseWriter, id uint64) { result(w, id, "6001") })
	archive, _ := archiveNode(t)
	useRPCList(t, rpcListFor(t, pruned, garbled, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
		t.Errorf("GetCode: got %x, %v, want the archive node's code", code, err)
	}
}

// The nodes that were down when the client connected come last, so that a read
// doesn't wait for them again.
func TestDownNodesComeLast(t *testing.T) {
	var downRequests atomic.Int64
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downRequests.Add(1)
		http.Error(w, "unavailable", http.StatusInternalServerError)
	}))
	t.Cleanup(down.Close)
	archive, _ := archiveNode(t)
	useRPCList(t, rpcListFor(t, down.URL, archive))
	client, err := NewClient(t.Context(), testChainID, "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for range 3 {
		if code, err := client.GetCode(t.Context(), Address{}, 7); err != nil || len(code) != 2 {
			t.Fatalf("GetCode: got %x, %v", code, err)
		}
	}
	if downRequests.Load() != 1 {
		t.Errorf("the node that was down got %d requests, want only the one when connecting", downRequests.Load())
	}
}

// transportFunc is an http.RoundTripper that is a function.
type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// fallbackClient returns a client of default nodes, whose first node has been
// checked, and that answers each request with the status and JSON-RPC response
// that responses returns, without a network.
func fallbackClient(t *testing.T, nodes []string, responses func(*http.Request, request) (int, map[string]any)) *Client {
	t.Helper()
	transport := transportFunc(func(req *http.Request) (*http.Response, error) {
		var call request
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			return nil, err
		}
		status, result := responses(req, call)
		result["jsonrpc"], result["id"] = "2.0", call.ID
		body, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	return &Client{
		chainID: testChainID, http: &http.Client{Transport: transport}, url: nodes[0], nodes: nodes, defaults: true,
		checked: map[string]bool{nodes[0]: true},
	}
}

// TestFallbackCancellation checks that a context that is canceled while a
// node's chain ID is checked, which answers correctly, ends the read with the
// context's error, not with the next node's answer.
func TestFallbackCancellation(t *testing.T) {
	nodes := []string{"http://primary.fixture", "http://archive.fixture"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := fallbackClient(t, nodes, func(r *http.Request, call request) (int, map[string]any) {
		if call.Method == "eth_chainId" {
			cancel()
			return http.StatusOK, map[string]any{"result": "0x1"}
		}
		return http.StatusOK, missing()
	})
	if _, err := c.GetCode(ctx, Address{}, 7); !errors.Is(err, context.Canceled) {
		t.Errorf("GetCode returned %v after cancellation, want the context's error", err)
	}
}

// TestFallbackCancellationDuringDataError checks that a read whose context is
// canceled while the next node answers with a server error ends with the
// context's error.
func TestFallbackCancellationDuringDataError(t *testing.T) {
	nodes := []string{"http://primary.fixture", "http://archive.fixture"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := fallbackClient(t, nodes, func(r *http.Request, call request) (int, map[string]any) {
		if call.Method == "eth_chainId" {
			return http.StatusOK, map[string]any{"result": "0x1"}
		}
		if r.URL.Host == "archive.fixture" {
			cancel()
			return http.StatusInternalServerError, map[string]any{}
		}
		return http.StatusOK, missing()
	})
	if _, err := c.GetCode(ctx, Address{}, 7); !errors.Is(err, context.Canceled) {
		t.Errorf("GetCode returned %v after cancellation during a node's error, want the context's error", err)
	}
}
