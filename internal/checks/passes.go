package checks

import (
	"context"
	"strings"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

// Pass is a rule of the Charter that a transaction provably passes, with a
// short description of why.
type Pass struct {
	Rule        string `json:"rule"`
	Description string `json:"description"`
}

// String returns the pass as a line of text: "passes", the rule, and the
// description, separated by two spaces.
func (p Pass) String() string {
	return strings.Join([]string{"passes", p.Rule, p.Description}, "  ")
}

// Result is the outcome of Analyze: the classification of a request, and the
// rules that its transaction passes, which are not a verdict.
type Result struct {
	Classification
	// Passes are the rules that the transaction passes, in rule order. It is never
	// nil, so that it encodes as an empty array.
	Passes []Pass `json:"passes"`
}

// String returns the classification as a line of text, followed by a line for
// each pass.
func (r Result) String() string {
	lines := []string{r.Classification.String()}
	for _, p := range r.Passes {
		lines = append(lines, p.String())
	}
	return strings.Join(lines, "\n")
}

// A pass is a rule of the Charter that the code proves a transaction passes, a
// fact about one rule and not a verdict: passing one rule says nothing about
// the others (Charter § 3.7), so the checks don't find a transaction secure by
// it. The arbitrate skill uses them, since an arbitration considers only the
// disputed rules, and a transaction is secure under them if it passes each.
// Only a rule whose conditions the code checks in full has a pass.
const passR40 = "network and Safe that the Charter covers"

// partAPasses returns the rules that the transaction passes, in rule order,
// given its classification c, reading the Safe's chain through env. R-4.0 is
// the two checks that the Charter lists: that the chain ID is one of Article
// I's, and that the address is a Safe under § 2.1 at proposal time. They are
// the first checks, so it passes unless c is insecure under R-4.0, and it
// doesn't depend on the calls.
//
// unsupportedSafe only compares the singleton's address with those of § 2.1, so
// the pass also needs code at the singleton at env's block. Those addresses are
// CREATE2 addresses of the official init code, so code there is the official
// deployment. A failed read is an error, not a pass.
//
// R-4.1 and R-4.2 have no pass: a call to another contract can change the
// Safe's storage by calling the Safe back, and the code can't rule that out.
func partAPasses(ctx context.Context, env *env, safe *safeID, c Classification) ([]Pass, error) {
	if c.Verdict == Insecure && c.Rule == "R-4.0" {
		return []Pass{}, nil
	}
	s, err := safeSingleton(ctx, env, safe)
	if err != nil {
		return nil, err
	}
	client, err := env.dial(ctx, safe.chainID.Uint64())
	if err != nil {
		return nil, err
	}
	code, err := client.GetCode(ctx, s.address, ethrpc.BlockNumber(env.block))
	if err != nil || len(code) == 0 {
		return []Pass{}, err
	}
	return []Pass{{Rule: "R-4.0", Description: passR40}}, nil
}
