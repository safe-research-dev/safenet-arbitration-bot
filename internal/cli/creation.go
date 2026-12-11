package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/creation"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
)

// creationReport is the JSON output of `arbot creation`.
type creationReport struct {
	ChainID uint64 `json:"chainId"`
	// SafeBlock is the request's Safe block, and SafeBlockTime its timestamp.
	SafeBlock     uint64         `json:"safeBlock"`
	SafeBlockTime time.Time      `json:"safeBlockTime"`
	Address       ethrpc.Address `json:"address"`
	// CodeHash and CodeSize are those of the account's code at the Safe block.
	CodeHash ethrpc.Hash `json:"codeHash"`
	CodeSize int         `json:"codeSize"`
	// Status is "created", "no-code" for an account with no code at the Safe block,
	// "delegated" for an EOA whose code is an EIP-7702 delegation, or
	// "code-changed" for an account whose code changed after the first block that
	// it has code. Only "created" has a creation.
	Status string `json:"status"`
	// Delegate is the account that a "delegated" account delegates to.
	Delegate *ethrpc.Address `json:"delegate,omitempty"`
	// Reason says why a "delegated" or "code-changed" account has no creation.
	Reason   string             `json:"reason,omitempty"`
	Creation *creation.Creation `json:"creation"`
}

// creationCommand shows when and how an account on the Safe's chain of a
// request got its code.
func creationCommand(ctx context.Context, e *env, args []string) error {
	flags := e.flagSet("creation")
	asJSON := flags.Bool("json", false, "write the creation as JSON")
	requestFile := flags.String("request-file", "", "read the Safe, its chain, and the block from the request in the JSON file at `path`, as written by arbot info -json")
	flags.Usage = func() {
		out := flags.Output()
		fmt.Fprintf(out, "Usage: %s creation [flags] -request-file <path> <address>\n\n", e.progname)
		fmt.Fprintf(out, "Shows when and how the account at address on the Safe's chain of a request got its code, as of the\n")
		fmt.Fprintf(out, "request's Safe block, without anything later. An account with no code then has no creation.\n\n")
		fmt.Fprintf(out, "An account whose code is an EIP-7702 delegation (0xef0100 and an address) is an externally owned account,\n")
		fmt.Fprintf(out, "not a contract: it has status delegated, with the delegate, and no creation.\n\n")
		fmt.Fprintf(out, "The block is the first one, up to the Safe block, at which the account has code, found by bisection,\n")
		fmt.Fprintf(out, "which needs a node that serves the code of old blocks. It assumes that the account never lost its\n")
		fmt.Fprintf(out, "code. If the code at that block isn't the code at the Safe block, the account lost it or changed it\n")
		fmt.Fprintf(out, "in between, and the status is code-changed, with no creation. An account that lost its code, such as\n")
		fmt.Fprintf(out, "by a SELFDESTRUCT before Cancun, and got the same code again can have either block: the search\n")
		fmt.Fprintf(out, "can land on the earlier incarnation or on the later one, with that incarnation's transaction and\n")
		fmt.Fprintf(out, "sender, which the code alone can't tell apart. So the age is not proven for an account whose code\n")
		fmt.Fprintf(out, "was ever removed. The time is that of the block, and the age is against the Safe block, the last\n")
		fmt.Fprintf(out, "block before the proposal.\n\n")
		fmt.Fprintf(out, "The transaction is the first of these that finds one in that block:\n\n")
		fmt.Fprintf(out, "  receipt  a transaction with no recipient whose receipt names the account as the contract that it\n")
		fmt.Fprintf(out, "           created. Its sender is the deployer, and the method is create.\n")
		fmt.Fprintf(out, "  trace    a CREATE or CREATE2 of the account in a trace of the block (debug_traceBlockByNumber with\n")
		fmt.Fprintf(out, "           the callTracer), in a transaction that didn't revert, with no reverted call around it. The\n")
		fmt.Fprintf(out, "           deployer is the account that ran it, which is not the sender of the transaction if a\n")
		fmt.Fprintf(out, "           contract did, such as a factory. The caller is the sender of the call that made it. If the\n")
		fmt.Fprintf(out, "           block has more than one such creation, no transaction is bound, since a contract can be created\n")
		fmt.Fprintf(out, "           and deleted in one transaction and created again in a later one. This needs a node that\n")
		fmt.Fprintf(out, "           serves traces.\n")
		fmt.Fprintf(out, "  derived  if no trace is available (public nodes rarely serve them), a successful transaction of the\n")
		fmt.Fprintf(out, "           block whose call data has a call that deploys the account with CREATE2 through the\n")
		fmt.Fprintf(out, "           deterministic deployment proxy 0x4e59..., Safe's singleton factory, or a CreateCall's\n")
		fmt.Fprintf(out, "           performCreate2: the address commits to the deployer, the salt and the init code. The call is the\n")
		fmt.Fprintf(out, "           transaction's own, or the one that a Safe's execTransaction makes in it (the Safe must have\n")
		fmt.Fprintf(out, "           logged ExecutionSuccess), or one of the MultiSend batch that it delegate calls. The caller is\n")
		fmt.Fprintf(out, "           the account that made the call, such as the Safe, which must be a Safe of a § 2.1 version at that\n")
		fmt.Fprintf(out, "           block. The deployer (the proxy, or a CreateCall of a § 2.1 version) must have had its code at\n")
		fmt.Fprintf(out, "           the block and at the block before it, and so must the MultiSend. Exactly one transaction must\n")
		fmt.Fprintf(out, "           have such a call, or none is bound. The address proves the deployer, the salt and the init\n")
		fmt.Fprintf(out, "           code, and these checks bind the transaction. It doesn't check the hash of the Safe transaction,\n")
		fmt.Fprintf(out, "           and it expands one level of batch.\n\n")
		fmt.Fprintf(out, "If none finds one, the output has the block and its time, no transaction, and the reason, such as\n")
		fmt.Fprintf(out, "that the node doesn't serve traces. That says nothing about who created the account. A node that\n")
		fmt.Fprintf(out, "fails to answer, such as for a rate limit, fails the command: run it again later.\n\n")
		flags.PrintDefaults()
	}
	if err := parse(flags, args, 1); err != nil {
		return err
	}
	address, err := ethrpc.ParseAddress(flags.Arg(0))
	if err != nil {
		return usageError(fmt.Sprintf("address %q: %v", flags.Arg(0), err))
	}
	safe, err := openSafe(ctx, e, *requestFile)
	if err != nil {
		return err
	}
	block := ethrpc.BlockNumber(safe.SafeBlock)
	report := creationReport{ChainID: safe.ChainID, SafeBlock: safe.SafeBlock, Address: address, Status: "no-code"}
	if report.SafeBlockTime, err = safe.eth.BlockTime(ctx, block); err != nil {
		return fmt.Errorf("reading the time of block %d: %w", block, err)
	}
	code, err := safe.eth.GetCode(ctx, address, block)
	if err != nil {
		return fmt.Errorf("reading the code of %s at block %d: %w", address, block, err)
	}
	report.CodeHash, report.CodeSize = ethrpc.Hash(keccak256.Hash(code)), len(code)
	if delegate, ok := creation.Delegate(code); ok {
		report.Status, report.Delegate = "delegated", &delegate
		report.Reason = fmt.Sprintf("the account's code is an EIP-7702 delegation to %s, so it is an externally owned account, not a contract, and has no creation", delegate)
	} else if len(code) > 0 {
		report.Status = "created"
		if report.Creation, err = creation.Find(ctx, safe.eth, address, block); errors.Is(err, creation.ErrCodeChanged) {
			report.Status, report.Reason, err = "code-changed", err.Error()+", so the age of its code is unknown", nil
		} else if err != nil {
			return err
		}
	}

	if *asJSON {
		return writeJSON(e.stdout, report)
	}
	fmt.Fprintf(e.stdout, "Account %s on chain %d, as of block %d at %s\n", report.Address, report.ChainID, report.SafeBlock, report.SafeBlockTime.Format(time.RFC3339))
	c := report.Creation
	switch {
	case report.Status == "no-code":
		_, err = fmt.Fprintf(e.stdout, "  Code      none, so no creation\n")
		return err
	case c == nil:
		fmt.Fprintf(e.stdout, "  Code      %d bytes, hash %s\n", report.CodeSize, report.CodeHash)
		_, err = fmt.Fprintf(e.stdout, "  No creation: %s\n", report.Reason)
		return err
	}
	fmt.Fprintf(e.stdout, "  Code      %d bytes, hash %s\n", report.CodeSize, report.CodeHash)
	fmt.Fprintf(e.stdout, "  Created   in block %d at %s, %s before the Safe block\n", c.Block, c.BlockTime.Format(time.RFC3339), report.SafeBlockTime.Sub(c.BlockTime))
	if c.TxHash == nil {
		_, err = fmt.Fprintf(e.stdout, "  No transaction found: %s\n", c.Reason)
		return err
	}
	fmt.Fprintf(e.stdout, "  Transaction  %s (%s)\n", c.TxHash, *c.Source)
	fmt.Fprintf(e.stdout, "  Sender       %s\n", c.Sender)
	if c.Caller != nil {
		fmt.Fprintf(e.stdout, "  Caller       %s\n", c.Caller)
	}
	fmt.Fprintf(e.stdout, "  Deployer     %s (%s)\n", c.Deployer, *c.Method)
	return nil
}
