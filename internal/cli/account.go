package cli

import (
	"context"
	"fmt"
	"math/big"

	"github.com/safe-research/safenet-arbitration-bot/internal/checks"
	"github.com/safe-research/safenet-arbitration-bot/internal/erc20"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

// accountReport is the JSON output of `arbot account`.
type accountReport struct {
	// ChainID is the chain that the account is read on: the Safe's chain, or the
	// -chain.
	ChainID   uint64 `json:"chainId"`
	SafeBlock uint64 `json:"safeBlock"`
	// SafeChainID is the Safe's chain, whose block SafeBlock is, and ProposalBlock
	// the last block of the -chain before the proposal time. Both are left out
	// unless -chain names another chain than the Safe's.
	SafeChainID   uint64 `json:"safeChainId,omitempty"`
	ProposalBlock uint64 `json:"proposalBlock,omitempty"`
	// Block is the block that the account is read as of: the Safe block, or with
	// -chain, the last block of that chain before the proposal time, unless -block
	// is set.
	Block uint64         `json:"block"`
	Safe  ethrpc.Address `json:"safe"`
	checks.Account
	// Balance is the account's balance of the native currency, in wei.
	Balance *big.Int `json:"balance"`
	// Nonce is the account's nonce: the number of transactions that it sent, or of
	// contracts that it created if it is a contract.
	Nonce uint64 `json:"nonce"`
	// ERC20 is what the account returns as an ERC-20 token, with the Safe's balance
	// of it, or nil if it doesn't answer as one.
	ERC20 *tokenReport `json:"erc20"`
}

// tokenReport is an ERC-20 token in the output of `arbot account`.
type tokenReport struct {
	Name   string `json:"name"`
	Symbol string `json:"symbol"`
	// Decimals is nil if the token doesn't return its decimals.
	Decimals *uint8 `json:"decimals"`
	// TotalSupply is the total supply that the token returns, in its smallest unit,
	// or nil if it doesn't return one.
	TotalSupply *big.Int `json:"totalSupply"`
	// SafeBalance is the Safe's balance of the token, in its smallest unit: with
	// -chain, that of the Safe's address on that chain.
	SafeBalance *big.Int `json:"safeBalance"`
	// Spender and SafeAllowance are the -spender address and the Safe's allowance
	// of the token to it, in its smallest unit, which are left out without
	// -spender, or if the token doesn't return an allowance.
	Spender       *ethrpc.Address `json:"spender,omitempty"`
	SafeAllowance *big.Int        `json:"safeAllowance,omitempty"`
}

// accountCommand shows an account on the Safe's chain of a request, as of its
// proposal.
func accountCommand(ctx context.Context, e *env, args []string) error {
	flags := e.flagSet("account")
	asJSON := flags.Bool("json", false, "write the account as JSON")
	requestFile := flags.String("request-file", "", "read the Safe, its chain, and the block from the request in the JSON file at `path`, as written by arbot info -json")
	blockFlag := flags.Uint64("block", 0, "read the account as of block `N`, which can't be after the request's Safe block, or with -chain, that chain's last block before the proposal time (default: that block)")
	chainFlag := flags.Uint64("chain", 0, "read the account on the chain with ID `N`, such as a bridge's destination, as of its last block before the proposal time (default: the Safe's chain)")
	spenderFlag := flags.String("spender", "", "for an ERC-20 token, also show the Safe's allowance of it to this `address`")
	flags.Usage = func() {
		out := flags.Output()
		fmt.Fprintf(out, "Usage: %s account [flags] -request-file <path> <address>\n\n", e.progname)
		fmt.Fprintf(out, "Shows the account at address on the Safe's chain of a request, as of the request's Safe block, or\n")
		fmt.Fprintf(out, "the earlier block -block, without anything later: its code hash and size, as arbot calls shows the\n")
		fmt.Fprintf(out, "accounts that a Safe calls, with whether it is the Safe itself and the contract of a § 2.1 Safe\n")
		fmt.Fprintf(out, "version that it is, if any, its balance of the native currency in wei, and its nonce.\n\n")
		fmt.Fprintf(out, "With -chain, it reads the account on another chain, such as the destination of a bridge, as of that\n")
		fmt.Fprintf(out, "chain's last block before the proposal time, which is onchain data as of the proposal (Charter §\n")
		fmt.Fprintf(out, "2.8): the request's Ethereum block on Ethereum Mainnet, and otherwise the block that a search of the\n")
		fmt.Fprintf(out, "chain's block times finds, or the earlier block -block. The Safe's address on another chain is another\n")
		fmt.Fprintf(out, "account, so it is never \"the Safe itself\" there, and an account without code there, an externally\n")
		fmt.Fprintf(out, "owned account, is controlled by the same key as on any other chain where it has no code. A contract\n")
		fmt.Fprintf(out, "at the same address on two chains can have other code and other owners on each.\n\n")
		fmt.Fprintf(out, "If the account answers balanceOf(address), and decimals() or else allowance(address,address), which\n")
		fmt.Fprintf(out, "an ERC-721 token doesn't have, as an ERC-20 token does, it also shows the name, symbol, decimals, and\n")
		fmt.Fprintf(out, "total supply that it returns, and the Safe's balance of it in its smallest unit, and with -spender,\n")
		fmt.Fprintf(out, "the Safe's allowance of it to the spender. Any contract can return any name and symbol, so they say\n")
		fmt.Fprintf(out, "what the contract claims to be, not what it is. The name and symbol are empty if it doesn't return\n")
		fmt.Fprintf(out, "strings for them, the decimals are \"-\" if its decimals() reverts, halts, or returns no data, and the\n")
		fmt.Fprintf(out, "total supply if it doesn't return one. A contract whose calls revert or halt, such as on an invalid\n")
		fmt.Fprintf(out, "opcode, or that answers decimals() with a number above 255 or data that isn't a number, isn't a token.\n\n")
		flags.PrintDefaults()
	}
	if err := parse(flags, args, 1); err != nil {
		return err
	}
	address, err := ethrpc.ParseAddress(flags.Arg(0))
	if err != nil {
		return usageError(fmt.Sprintf("address %q: %v", flags.Arg(0), err))
	}
	spender, err := addressFlag("spender", *spenderFlag)
	if err != nil {
		return err
	}
	safe, err := openSafe(ctx, e, *requestFile)
	if err != nil {
		return err
	}
	chain, err := safe.chain(ctx, e, *chainFlag)
	if err != nil {
		return err
	}
	if err := checkBlock(*blockFlag, chain); err != nil {
		return err
	}
	report := accountReport{ChainID: chain.ChainID, SafeBlock: safe.SafeBlock, Block: chain.Block, Safe: safe.Safe}
	if chain.Other {
		report.SafeChainID, report.ProposalBlock = safe.ChainID, chain.Block
	}
	if isSet(flags, "block") {
		report.Block = *blockFlag
	}
	block := ethrpc.BlockNumber(report.Block)
	eth := chain.eth

	if report.Account, err = checks.NewCallReader(eth, safe.Safe, block).Account(ctx, address); err != nil {
		return fmt.Errorf("reading the code of %s at block %d: %w", address, block, err)
	}
	// The Safe's address on another chain isn't the Safe.
	report.Self = report.Self && !chain.Other
	if report.Balance, err = eth.GetBalance(ctx, address, block); err != nil {
		return fmt.Errorf("reading the balance of %s at block %d: %w", address, block, err)
	}
	if report.Nonce, err = eth.GetTransactionCount(ctx, address, block); err != nil {
		return fmt.Errorf("reading the nonce of %s at block %d: %w", address, block, err)
	}
	if report.CodeSize > 0 {
		token, err := erc20.Read(ctx, eth, address, safe.Safe, block)
		if err != nil {
			return err
		}
		if token != nil {
			report.ERC20 = &tokenReport{
				Name: token.Name, Symbol: token.Symbol, Decimals: token.Decimals, TotalSupply: token.TotalSupply, SafeBalance: token.Balance,
			}
			if spender != nil {
				allowance, err := erc20.Allowance(ctx, eth, address, safe.Safe, *spender, block)
				if err != nil {
					return err
				}
				if allowance != nil {
					report.ERC20.Spender, report.ERC20.SafeAllowance = spender, allowance
				}
			}
		}
	}

	if *asJSON {
		return writeJSON(e.stdout, report)
	}
	fmt.Fprintf(e.stdout, "Account %s on chain %d, as of block %d\n", report.Address, report.ChainID, report.Block)
	if report.CodeSize == 0 {
		fmt.Fprintf(e.stdout, "  Code      none\n")
	} else {
		fmt.Fprintf(e.stdout, "  Code      %d bytes, hash %s\n", report.CodeSize, report.CodeHash)
	}
	if report.Self {
		fmt.Fprintf(e.stdout, "  Safe      the Safe itself\n")
	}
	if report.Contract != nil {
		fmt.Fprintf(e.stdout, "  Contract  %s\n", report.Contract)
	}
	fmt.Fprintf(e.stdout, "  Balance   %s wei\n", report.Balance)
	fmt.Fprintf(e.stdout, "  Nonce     %d\n", report.Nonce)
	if t := report.ERC20; t != nil {
		fmt.Fprintf(e.stdout, "\nERC-20 token\n")
		fmt.Fprintf(e.stdout, "  Name          %q\n", t.Name)
		fmt.Fprintf(e.stdout, "  Symbol        %q\n", t.Symbol)
		if t.Decimals != nil {
			fmt.Fprintf(e.stdout, "  Decimals      %d\n", *t.Decimals)
		} else {
			fmt.Fprintf(e.stdout, "  Decimals      -\n")
		}
		if t.TotalSupply != nil {
			fmt.Fprintf(e.stdout, "  Total supply  %s\n", t.TotalSupply)
		} else {
			fmt.Fprintf(e.stdout, "  Total supply  -\n")
		}
		fmt.Fprintf(e.stdout, "  Safe balance  %s\n", t.SafeBalance)
		if t.Spender != nil {
			fmt.Fprintf(e.stdout, "  Safe allowance to %s  %s\n", t.Spender, t.SafeAllowance)
		}
	}
	return nil
}

// checkBlock returns a usage error if block, the -block flag, is after the
// chain's last block before the proposal time.
func checkBlock(block uint64, chain *chainRef) error {
	if block <= chain.Block {
		return nil
	}
	if chain.Other {
		return usageError(fmt.Sprintf("-block %d is after block %d, the last block of chain %d before the proposal time", block, chain.Block, chain.ChainID))
	}
	return usageError(fmt.Sprintf("-block %d is after the request's Safe block %d", block, chain.Block))
}
