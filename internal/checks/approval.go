package checks

import (
	"bytes"
	"context"

	"github.com/safe-research/safenet-arbitration-bot/internal/erc20"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
)

// maxApprovalCheck finds a call by the Safe to an ERC-20 token's approve, with
// the maximum uint256 amount, insecure under R-4.5 of the Charter
// (bafkreigg6ajqdb52kb644wcxegurt7r6jlclru4mjy3lwxkbh6avm3vgre): "A transaction
// is insecure if it grants a functionally unlimited approval (§ 2.5)", and a
// max uint256 ERC-20 approval always is, which the Council rules immediately.
//
// The check matches the canonical encoding of the call only: a call, with no
// value, whose data is exactly the selector, a spender with zero upper bytes
// that isn't the zero address, which some tokens reject, and the amount. A
// token can reject other data, so a call with it abstains, as do
// increaseAllowance and permit, other functions that grant approvals, and
// delegate calls. The account must answer as an ERC-20 token does at the block,
// with the allowance that an ERC-721 token, whose approve has the same
// selector, doesn't have.
var maxApprovalCheck = check{
	verdict:     Insecure,
	rule:        "R-4.5",
	description: "approves the maximum uint256 amount of an ERC-20 token",
	fn: func(ctx context.Context, env *env, safe *safeID, c call) (bool, error) {
		if c.operation != safenet.OperationCall || c.value.Sign() != 0 || len(c.data) != 4+64 {
			return false, nil
		}
		spender := ethrpc.Address(c.data[16:36])
		if spender == (ethrpc.Address{}) || !bytes.Equal(c.data, solabi.Call(approveSelector, spender, maxUint256)) {
			return false, nil
		}
		return isERC20(ctx, env, safe, c.to)
	},
}

var approveSelector = solabi.Selector("approve(address,uint256)")

// isERC20 reports whether the account token answers as an ERC-20 token does at
// env's block, with balanceOf, decimals or else allowance, and allowance, as
// erc20.Read and erc20.Allowance report.
func isERC20(ctx context.Context, env *env, safe *safeID, token ethrpc.Address) (bool, error) {
	client, err := env.dial(ctx, safe.chainID.Uint64())
	if err != nil {
		return false, err
	}
	block := ethrpc.BlockNumber(env.block)
	t, err := erc20.Read(ctx, client, token, safe.address, block)
	if err != nil {
		return false, err
	}
	if t == nil {
		return false, nil
	}
	allowance, err := erc20.Allowance(ctx, client, token, safe.address, safe.address, block)
	return allowance != nil, err
}
