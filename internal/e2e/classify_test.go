package e2e_test

import (
	"math/big"
	"testing"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/e2e"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// TestClassifyMaxApproval runs `arbot classify` on Safe transactions that call
// approve on the fee token, WETH9, which the Mainnet node has before the
// proposals: with the maximum amount, which is insecure, and with one less,
// which no check decides.
func TestClassifyMaxApproval(t *testing.T) {
	t.Parallel()
	n := e2e.NewTestnet(t)
	spender := ethrpc.Address{0: 0x5b, 19: 2}
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	propose := func(amount *big.Int) *e2e.Request {
		return n.ProposeTransaction(func(tx *safenet.SafeTransaction) {
			tx.To, tx.Value, tx.Operation = n.Artifacts.FeeToken, new(big.Int), safenet.OperationCall
			tx.Data = solabi.Call(solabi.Selector("approve(address,uint256)"), spender, amount)
		})
	}
	unlimited, almost := propose(max), propose(new(big.Int).Sub(max, big.NewInt(1)))

	// The Mainnet node's blocks are earlier than the proposals until it mines up to
	// them.
	n.InstallFeeToken(n.Mainnet)
	n.Mainnet.MineUntil(n.Header(unlimited.Block).Time())
	n.Mainnet.MineUntil(n.Header(almost.Block).Time().Add(time.Second))

	arbot := n.Arbot()
	for _, test := range []struct {
		name    string
		request *e2e.Request
		want    string
	}{
		{"maximum amount", unlimited, "insecure  R-4.5  approves the maximum uint256 amount of an ERC-20 token\n"},
		{"one less than the maximum", almost, "unclassified\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := string(arbot.Run(t, "classify", test.request.ID.String())); got != test.want {
				t.Errorf("classify: got output %q, want %q", got, test.want)
			}
		})
	}
}
