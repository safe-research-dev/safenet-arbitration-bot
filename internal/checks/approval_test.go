package checks

import (
	"math/big"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

func TestMaxApproval(t *testing.T) {
	safe := &safeID{address: ethrpc.Address{0: 0x5a, 19: 1}, chainID: big.NewInt(ethrpc.Mainnet)}
	spender := ethrpc.Address{0: 0x5b, 19: 2}
	token, nft, nftWithDecimals, noCode, noBalance, badDecimals := ethrpc.Address{19: 0x71}, ethrpc.Address{19: 0x72}, ethrpc.Address{19: 0x73}, ethrpc.Address{19: 0x74}, ethrpc.Address{19: 0x75}, ethrpc.Address{19: 0x76}

	one := solabi.Encode(uint64(1))
	node := &fakeNode{accounts: map[ethrpc.Address]account{
		// An ERC-20 token with decimals.
		token: {results: map[[4]byte][]byte{
			solabi.Selector("decimals()"):                 solabi.Encode(uint64(18)),
			solabi.Selector("balanceOf(address)"):         one,
			solabi.Selector("allowance(address,address)"): one,
		}},
		// Accounts that answer allowance, but aren't read as tokens: one without
		// balanceOf, and one whose decimals() isn't a uint8.
		noBalance: {results: map[[4]byte][]byte{solabi.Selector("allowance(address,address)"): one}},
		badDecimals: {results: map[[4]byte][]byte{
			solabi.Selector("decimals()"):                 solabi.Encode(uint64(256)),
			solabi.Selector("balanceOf(address)"):         one,
			solabi.Selector("allowance(address,address)"): one,
		}},
		// An ERC-721 token, which has balanceOf, but no allowance.
		nft: {results: map[[4]byte][]byte{solabi.Selector("balanceOf(address)"): one}},
		// An ERC-721 token with decimals(), which has the same approve selector.
		nftWithDecimals: {results: map[[4]byte][]byte{solabi.Selector("decimals()"): solabi.Encode(uint64(0)), solabi.Selector("balanceOf(address)"): one}},
	}}
	at := &env{dial: node.dialer(t, testSafeBlock), block: testSafeBlock}

	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	approve := func(to ethrpc.Address, spender ethrpc.Address, amount *big.Int) call {
		return call{
			to: to, value: new(big.Int), operation: safenet.OperationCall,
			data: solabi.Call(solabi.Selector("approve(address,uint256)"), spender, amount),
		}
	}
	with := func(c call, change func(c *call)) call {
		change(&c)
		return c
	}
	maxApprove := approve(token, spender, max)
	dirty := with(maxApprove, func(c *call) { c.data = append([]byte{}, c.data...); c.data[4] = 0xff })

	tests := []struct {
		name string
		c    call
		want bool
	}{
		{"max approval", maxApprove, true},
		{"batched max approval", with(maxApprove, func(c *call) { c.kind = Batched }), true},
		{"amount one below the max", approve(token, spender, new(big.Int).Sub(max, big.NewInt(1))), false},
		{"zero amount", approve(token, spender, new(big.Int)), false},
		{"zero spender", approve(token, ethrpc.Address{}, max), false},
		{"spender with dirty bits", dirty, false},
		{"approval with trailing data", with(maxApprove, func(c *call) { c.data = append(append([]byte{}, c.data...), 0) }), false},
		{"approval with truncated amount", with(maxApprove, func(c *call) { c.data = c.data[:67] }), false},
		{"approval with value", with(maxApprove, func(c *call) { c.value = big.NewInt(1) }), false},
		{"delegate call", with(maxApprove, func(c *call) { c.operation = safenet.OperationDelegateCall }), false},
		{"another function", with(maxApprove, func(c *call) {
			c.data = solabi.Call(solabi.Selector("increaseAllowance(address,uint256)"), spender, max)
		}), false},
		{"no data", with(maxApprove, func(c *call) { c.data = nil }), false},
		{"ERC-721 token without allowance", approve(nft, spender, max), false},
		{"ERC-721 token with decimals", approve(nftWithDecimals, spender, max), false},
		{"account without balanceOf", approve(noBalance, spender, max), false},
		{"account with decimals that aren't a uint8", approve(badDecimals, spender, max), false},
		{"account without code", approve(noCode, spender, max), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := maxApprovalCheck.match(t.Context(), at, safe, test.c)
			if err != nil || got != test.want {
				t.Errorf("match() = %v, %v; want %v", got, err, test.want)
			}
		})
	}

	// A node that doesn't answer is an error, not a token that isn't one.
	t.Run("node error", func(t *testing.T) {
		node.fail = "eth_call"
		failing := &env{dial: node.dialer(t, testSafeBlock), block: testSafeBlock}
		if got, err := maxApprovalCheck.match(t.Context(), failing, safe, maxApprove); err == nil {
			t.Errorf("match() = %v, nil; want an error", got)
		}
	})
}
