package checks

import (
	"math/big"
	"slices"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

// rules returns the rules of passes.
func rules(passes []Pass) []string {
	r := []string{}
	for _, p := range passes {
		r = append(r, p.Rule)
	}
	return r
}

// TestAnalyze checks that a transaction passes R-4.0 when it isn't insecure
// under it and its Safe's singleton has code, whatever it calls. A proxy whose
// singleton has no code is still classified as before, but doesn't pass.
func TestAnalyze(t *testing.T) {
	safe := ethrpc.Address{0: 0x5a, 19: 0xcb}
	other := ethrpc.Address{19: 0x70}
	onSafe := func(tx safenet.SafeTransaction, chainID int64) safenet.SafeTransaction {
		tx.ChainID = big.NewInt(chainID)
		return tx
	}
	for _, test := range []struct {
		name    string
		tx      safenet.SafeTransaction
		account account
		// noSingleton is whether the singleton has no code.
		noSingleton bool
		want        []string
	}{
		{"call to another account", safenet.SafeTransaction{Safe: safe, To: other}, proxy(safeProxy130, singletonOf("1.3.0")), false, []string{"R-4.0"}},
		{"call to the Safe", safenet.SafeTransaction{Safe: safe, To: safe, Data: []byte{1, 2, 3, 4}}, proxy(safeProxy130, singletonOf("1.3.0")), false, []string{"R-4.0"}},
		{"delegate call", safenet.SafeTransaction{Safe: safe, To: other, Operation: safenet.OperationDelegateCall}, proxy(safeProxy130, singletonOf("1.3.0")), false, []string{"R-4.0"}},
		{"network that the Charter doesn't cover", onSafe(safenet.SafeTransaction{Safe: safe, To: other}, 10), account{}, false, []string{}},
		{"proxy whose singleton has no code", safenet.SafeTransaction{Safe: safe, To: other}, proxy(safeProxy130, singletonOf("1.4.1")), true, []string{}},
		{"no code", safenet.SafeTransaction{Safe: safe, To: other}, account{}, false, []string{}},
		{"proxy of another singleton", safenet.SafeTransaction{Safe: safe, To: other}, proxy(safeProxy130, ethrpc.Address{19: 0x71}), false, []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			safeVersions.Clear()
			node := &fakeNode{accounts: map[ethrpc.Address]account{safe: test.account}}
			if !test.noSingleton {
				node.accounts[ethrpc.Address(test.account.slot0[12:])] = account{code: ethrpc.Bytes{0x60, 0x80}}
			}
			r, err := Analyze(t.Context(), node.dialer(t, testSafeBlock), request(test.tx))
			if err != nil {
				t.Fatal(err)
			}
			if got := rules(r.Passes); !slices.Equal(got, test.want) || r.Passes == nil {
				t.Errorf("Analyze() passes %v, want %v", r.Passes, test.want)
			}
			if test.name == "proxy whose singleton has no code" && r.Classification != (Classification{}) {
				t.Errorf("Analyze() = %+v, want it unclassified as before", r.Classification)
			}
			if r.Verdict == Insecure && slices.Contains(rules(r.Passes), r.Rule) {
				t.Errorf("Analyze() is insecure under %s, which it also passes", r.Rule)
			}
		})
	}
}

// TestAnalyzeOffNetworkReadsNothing checks that a Safe on a network that the
// Charter doesn't cover has no passes, and that finding so reads nothing.
func TestAnalyzeOffNetworkReadsNothing(t *testing.T) {
	safeVersions.Clear()
	node := &fakeNode{}
	tx := safenet.SafeTransaction{Safe: ethrpc.Address{19: 0x5a}, ChainID: big.NewInt(10)}
	r, err := Analyze(t.Context(), node.dialer(t, testSafeBlock), request(tx))
	if err != nil || r.Classification != offNetwork.classification() || r.Passes == nil || len(r.Passes) != 0 {
		t.Errorf("Analyze() = %+v, %v; want %+v and no passes", r, err, offNetwork.classification())
	}
	if n := node.reads.Load(); n != 0 {
		t.Errorf("Analyze() read the chain %d times, want 0", n)
	}
}

func TestAnalyzeError(t *testing.T) {
	safeVersions.Clear()
	node := &fakeNode{fail: "eth_getCode"}
	if _, err := Analyze(t.Context(), node.dialer(t, testSafeBlock), request(safenet.SafeTransaction{})); err == nil {
		t.Error("Analyze() succeeded, want an error when the node fails")
	}
}

func TestResultString(t *testing.T) {
	for _, test := range []struct {
		r    Result
		want string
	}{
		{Result{Passes: []Pass{}}, "unclassified"},
		{
			Result{Classification: Classification{Verdict: Insecure, Rule: "R-4.5", Description: "approves"}, Passes: []Pass{{"R-4.0", "ok"}}},
			"insecure  R-4.5  approves\npasses  R-4.0  ok",
		},
	} {
		if got := test.r.String(); got != test.want {
			t.Errorf("%+v.String() = %q, want %q", test.r, got, test.want)
		}
	}
}
