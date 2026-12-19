package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

// TestOtherChain checks that arbot account and arbot safe read another chain
// than the Safe's with -chain, as of its last block before the proposal: for a
// Safe on Gnosis Chain, Ethereum Mainnet as of the request's Ethereum block.
func TestOtherChain(t *testing.T) {
	owner := ethrpc.Address{0: 0x0e, 19: 1}
	gnosis := &stateNode{chainID: ethrpc.Gnosis, blocks: map[uint64]map[ethrpc.Address]stateAccount{
		50: {stateSafe: safeAccount(1, 4, owner)},
	}}
	mainnet := &stateNode{blocks: map[uint64]map[ethrpc.Address]stateAccount{
		190: {stateSafe: safeAccount(1, 0, owner)},
		200: {stateSafe: safeAccount(2, 7, owner, stateEOA), stateEOA: {balance: 5, nonce: 9}},
	}}
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, fmt.Appendf(nil, `{"rpcs": {"1": %q, "100": %q}}`, mainnet.serve(t), gnosis.serve(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(dir, "request.json")
	data := fmt.Appendf(nil, `{"proposal": {"ethereumBlock": 200, "safeBlock": 50, "transaction": {"chainId": 100, "safe": %q}}}`, stateSafe)
	if err := os.WriteFile(request, data, 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, args ...string) map[string]any {
		t.Helper()
		code, stdout, stderr := runArbot(t, append([]string{"-config", config}, args...)...)
		if code != 0 {
			t.Fatalf("%v: got status %d, stderr %q", args, code, stderr)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("decoding %v: %v", args, err)
		}
		return got
	}
	check := func(t *testing.T, name string, got map[string]any, want map[string]any) {
		t.Helper()
		for key, value := range want {
			if fmt.Sprint(got[key]) != fmt.Sprint(value) {
				t.Errorf("%s: %s is %v, want %v", name, key, got[key], value)
			}
		}
	}

	t.Run("account", func(t *testing.T) {
		got := run(t, "account", "-json", "-chain", "1", "-request-file", request, stateSafe.String())
		// The Safe's address on Mainnet is another account than the Safe.
		check(t, "account -chain 1 of the Safe's address", got, map[string]any{
			"chainId": 1, "safeChainId": 100, "safeBlock": 50, "proposalBlock": 200, "block": 200, "self": false,
		})
		got = run(t, "account", "-json", "-chain", "1", "-request-file", request, stateEOA.String())
		check(t, "account -chain 1 of an EOA", got, map[string]any{"codeSize": 0, "balance": 5, "nonce": 9})
		got = run(t, "account", "-json", "-chain", "1", "-block", "190", "-request-file", request, stateSafe.String())
		check(t, "account -chain 1 -block 190", got, map[string]any{"block": 190, "proposalBlock": 200})
		// The Safe's own chain is read as without -chain.
		got = run(t, "account", "-json", "-chain", "100", "-request-file", request, stateSafe.String())
		check(t, "account -chain 100", got, map[string]any{"chainId": 100, "block": 50, "self": true, "safeChainId": nil, "proposalBlock": nil})

		code, _, stderr := runArbot(t, "-config", config, "account", "-chain", "1", "-block", "201", "-request-file", request, stateEOA.String())
		if code != 2 || !strings.Contains(stderr, "-block 201 is after block 200, the last block of chain 1 before the proposal time") {
			t.Errorf("account -chain 1 -block 201: got status %d, stderr %q; want a usage error", code, stderr)
		}
	})

	t.Run("safe", func(t *testing.T) {
		got := run(t, "safe", "-json", "-chain", "1", "-request-file", request)
		check(t, "safe -chain 1", got, map[string]any{"chainId": 1, "safeChainId": 100, "safeBlock": 50, "block": 200, "threshold": 2, "nonce": 7})
		if owners := fmt.Sprint(got["owners"]); owners != fmt.Sprint([]any{strings.ToLower(owner.String()), strings.ToLower(stateEOA.String())}) {
			t.Errorf("safe -chain 1: owners %s, want %s and %s", owners, owner, stateEOA)
		}
		got = run(t, "safe", "-json", "-chain", "1", "-block", "190", "-request-file", request)
		check(t, "safe -chain 1 -block 190", got, map[string]any{"block": 190, "threshold": 1})
		got = run(t, "safe", "-json", "-request-file", request)
		check(t, "safe", got, map[string]any{"chainId": 100, "nonce": 4, "safeChainId": nil, "block": nil})

		// An account that isn't a Safe on the other chain has no settings.
		code, _, stderr := runArbot(t, "-config", config, "safe", "-chain", "1", "-address", stateEOA.String(), "-request-file", request)
		if code != 1 || !strings.Contains(stderr, "isn't a Safe of a § 2.1 version at block 200: it has no code") {
			t.Errorf("safe -chain 1 -address of an EOA: got status %d, stderr %q; want a failure", code, stderr)
		}
	})
}
