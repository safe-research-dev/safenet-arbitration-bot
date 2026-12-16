// Package calldecode decodes the data of a call to a contract with the ABI that
// Sourcify verified for the contract's code, or, for an EIP-2535 diamond, for
// the code of the facet that the diamond names for the call's selector.
//
// Sourcify is an offchain source (Charter § 3.4): the ABI is the compiler's
// description of the code that Sourcify compiled, which is the contract's code
// at the block, so the decoded arguments are what that code reads from the
// data. The names of functions and parameters are those that the contract's
// author chose, so they say what the author called them, not what the code does
// with them.
package calldecode

import (
	"bytes"
	"context"
	"fmt"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
	"github.com/safe-research/safenet-arbitration-bot/internal/sourcify"
)

// Chain reads a chain's state, like an *ethrpc.Client.
type Chain interface {
	GetCode(ctx context.Context, address ethrpc.Address, block ethrpc.BlockNumber) (ethrpc.Bytes, error)
	Call(ctx context.Context, call ethrpc.CallRequest, block ethrpc.BlockNumber) (ethrpc.Bytes, error)
}

// The reasons that a Report has no function.
const (
	// NoCode is the reason for a call to an account without code, or for a
	// diamond's facet without code, which runs no code, and succeeds.
	NoCode = "no-code"
	// NoSelector is the reason for data shorter than a selector, with which a
	// contract compiled from Solidity runs its receive or fallback function.
	NoSelector = "no-selector"
	// Unverified is the reason for a contract, or the facet that a diamond names,
	// that Sourcify hasn't verified, so its functions are unknown.
	Unverified = "unverified"
	// NoFunction is the reason for a selector that the verified ABI has no function
	// for. A contract compiled from Solidity runs its fallback function for it, and
	// reverts without one.
	NoFunction = "no-function"
)

// The sources of a Function's ABI.
const (
	// Contract is the ABI of the contract called.
	Contract = "contract"
	// Facet is the ABI of the facet that the diamond called names.
	Facet = "facet"
)

// Report is the data of a call, decoded.
type Report struct {
	// Address is the account called, and Data the call's data.
	Address ethrpc.Address `json:"address"`
	Data    ethrpc.Bytes   `json:"data"`
	// Selector is the first 4 bytes of the data, or nil if it is shorter.
	Selector ethrpc.Bytes `json:"selector"`
	// Contract is the lookup of the account called in Sourcify.
	Contract *sourcify.Lookup `json:"contract"`
	// Facet is the lookup of the facet that the account names for the selector, as
	// an EIP-2535 diamond, or nil if it names none. It is only looked up for a
	// contract whose verified ABI has no function with the selector, and that has a
	// fallback function or isn't verified.
	Facet *sourcify.Lookup `json:"facet"`
	// Function is the function that the data calls, decoded, or nil, with the
	// Reason, if it is unknown.
	Function *Function `json:"function"`
	Reason   string    `json:"reason,omitempty"`
}

// Function is a function of a verified ABI, and the arguments that a call's
// data has for it.
type Function struct {
	// ABI is the ABI that the function is from: Contract or Facet.
	ABI             string `json:"abi"`
	Name            string `json:"name"`
	Signature       string `json:"signature"`
	StateMutability string `json:"stateMutability"`
	// Args are the arguments, or nil, with the Error, if the data after the
	// selector doesn't decode as the function's arguments, so that a contract
	// compiled with Solidity's ABI decoder v2 reverts.
	Args  []solabi.Value `json:"args"`
	Error string         `json:"error,omitempty"`
}

// facetAddressSelector is the selector of the EIP-2535 loupe function
// facetAddress(bytes4), which returns the facet that a diamond delegates a call
// with the selector to, or the zero address.
var facetAddressSelector = solabi.Selector("facetAddress(bytes4)")

// Decode decodes data, the data of a call to address on chain at block, with
// the ABI that repo verified for the code of address at the block. If that ABI
// has no function with the data's selector, and the contract has a fallback
// function or isn't verified, it asks the contract for the facet of the
// selector with facetAddress(bytes4), as an EIP-2535 diamond, and decodes data
// with the ABI that repo verified for the facet's code at the block, if it
// names one. It fails if the code that repo verified for either isn't its code
// at the block, if an ABI is invalid, or if the chain fails to answer.
func Decode(ctx context.Context, chain Chain, repo sourcify.Repository, chainID uint64, block ethrpc.BlockNumber, address ethrpc.Address, data []byte) (*Report, error) {
	report := &Report{Address: address, Data: bytes.Clone(data)}
	if report.Data == nil {
		report.Data = ethrpc.Bytes{}
	}
	lookup, contract, err := fetch(ctx, chain, repo, chainID, block, address)
	if err != nil {
		return nil, err
	}
	report.Contract = lookup
	if lookup.Status == sourcify.NoCode {
		report.Reason = NoCode
		return report, nil
	}
	if len(data) < 4 {
		report.Reason = NoSelector
		return report, nil
	}
	selector := [4]byte(data[:4])
	report.Selector = ethrpc.Bytes(selector[:])

	if contract != nil {
		entry, err := function(contract.ABI, selector)
		if err != nil {
			return nil, fmt.Errorf("ABI of %s: %w", address, err)
		}
		if entry != nil {
			report.Function = decodeArgs(Contract, entry, data[4:])
			return report, nil
		}
		if !hasFallback(contract.ABI) {
			report.Reason = NoFunction
			return report, nil
		}
	}

	facet, err := facetAddress(ctx, chain, block, address, selector)
	if err != nil {
		return nil, err
	}
	if facet == nil {
		report.Reason = NoFunction
		if contract == nil {
			report.Reason = Unverified
		}
		return report, nil
	}
	lookup, contract, err = fetch(ctx, chain, repo, chainID, block, *facet)
	if err != nil {
		return nil, err
	}
	report.Facet = lookup
	if contract == nil {
		// A delegate call to a facet without code runs no code, and succeeds.
		report.Reason = Unverified
		if lookup.Status == sourcify.NoCode {
			report.Reason = NoCode
		}
		return report, nil
	}
	entry, err := function(contract.ABI, selector)
	if err != nil {
		return nil, fmt.Errorf("ABI of facet %s: %w", *facet, err)
	}
	if entry == nil {
		report.Reason = NoFunction
		return report, nil
	}
	report.Function = decodeArgs(Facet, entry, data[4:])
	return report, nil
}

// fetch looks up the contract at address in repo, as of its code at block. The
// contract is nil unless repo verified it.
func fetch(ctx context.Context, chain Chain, repo sourcify.Repository, chainID uint64, block ethrpc.BlockNumber, address ethrpc.Address) (*sourcify.Lookup, *sourcify.Contract, error) {
	code, err := chain.GetCode(ctx, address, block)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the code of %s at block %d: %w", address, block, err)
	}
	return sourcify.Fetch(ctx, repo, chainID, address, code, sourcify.ABI)
}

// function returns the function of abi with the selector, or nil if it has
// none. It fails if the ABI has an invalid function, or two with the selector.
func function(abi []solabi.ABIEntry, selector [4]byte) (*solabi.ABIEntry, error) {
	var found *solabi.ABIEntry
	for i, entry := range abi {
		if entry.Type != "function" {
			continue
		}
		signature, err := entry.Signature()
		if err != nil {
			return nil, err
		}
		if solabi.Selector(signature) != selector {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("two functions have the selector %s", ethrpc.Bytes(selector[:]))
		}
		found = &abi[i]
	}
	return found, nil
}

// hasFallback reports whether abi has a fallback function, which a contract
// compiled from Solidity runs for a selector that it has no function for, as a
// diamond does to delegate the call to a facet.
func hasFallback(abi []solabi.ABIEntry) bool {
	for _, entry := range abi {
		if entry.Type == "fallback" {
			return true
		}
	}
	return false
}

// decodeArgs decodes args, the data after a selector, as the arguments of the
// function entry of the ABI from source.
func decodeArgs(source string, entry *solabi.ABIEntry, args []byte) *Function {
	signature, _ := entry.Signature()
	f := &Function{ABI: source, Name: entry.Name, Signature: signature, StateMutability: entry.Mutability()}
	values, err := solabi.DecodeValues(entry.Inputs, args)
	if err != nil {
		f.Error = err.Error()
		return f
	}
	f.Args = values
	return f
}

// facetAddress returns the facet that the contract at address returns for the
// selector from facetAddress(bytes4) at block, or nil if the call reverts or
// halts, as it does for a contract that isn't a diamond, or returns the zero
// address, or data that isn't an address.
func facetAddress(ctx context.Context, chain Chain, block ethrpc.BlockNumber, address ethrpc.Address, selector [4]byte) (*ethrpc.Address, error) {
	var arg solabi.Word
	copy(arg[:], selector[:])
	ret, err := chain.Call(ctx, ethrpc.CallRequest{To: address, Data: solabi.Call(facetAddressSelector, arg)}, block)
	if ethrpc.Reverted(err) || ethrpc.Halted(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("calling facetAddress(%s) on %s at block %d: %w", ethrpc.Bytes(selector[:]), address, block, err)
	}
	if len(ret) != 32 || !isZero(ret[:12]) || isZero(ret[12:]) {
		return nil, nil
	}
	facet := ethrpc.Address(ret[12:])
	return &facet, nil
}

func isZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
