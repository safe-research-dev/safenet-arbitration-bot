# Evidence for R-4.4 and R-4.5

Run these steps after the steps that every case runs (see `agents/detective.md`). R-4.4: the transaction grants spend authority, operator rights or an equivalent permission to a target outside the expected target set (§ 2.4). R-4.5: it grants a functionally unlimited approval (§ 2.5). Both need each grant, its token, and the Safe's history with the spender. Run steps 2 to 6 for each grant. A permission through another contract, such as a Permit2 allowance, is a second grant: list both.

1. **The grants**: the calls file.
   - Shows: each ERC-20 `approve(spender, amount)` with its token, and the calls that follow an approval in the same batch with their decoded arguments, and any `creates` address. A max `uint256` amount is `115792089237316195423570985008687907853269984665640564039457584007913129639935`. `arbot classify` finds an `approve` of that amount on an ERC-20 token `insecure` under R-4.5 itself, so for R-4.5 this playbook covers the other amounts.
   - Can't show: a permission that a function grants without naming it, or the arguments of a function that isn't decoded, such as an `approve` followed by a call that burns or bridges the tokens to a recipient. Record those as gaps. `arbot calls` doesn't decode `setApprovalForAll(operator, approved)` and other grants of authority: an undecoded call that could grant authority is a material gap. Run `arbot signatures` on its account for the verified ABI, if there is one. A selector match is a candidate until the contract's code or its Sourcify source shows what the function does. `0xc3f9a39d…` read an `approve` and the `depositForBurn` that used it as one permission whose target was the mint recipient, and flagged that as a novel question (§ 5.1): record the call's recipient, and leave the conclusion to the `prosecutor`.
2. **The token with its spender**: `arbot account -json -spender <spender> -request-file <path> <token>`.
   - Shows: whether the token answers as an ERC-20 (`erc20` isn't null), its decimals and total supply, the Safe's balance, and the Safe's allowance to the spender, at `safeBlock`. Give the amount as a share of the supply and of the balance, as a derived fact (§ 2.5).
   - Can't show: an ERC-721 or ERC-1155 operator approval, or a token's type beyond answering as an ERC-20.
3. **The spender**: `arbot account -json -request-file <path> <spender>`. With code: `arbot signatures -json -request-file <path> <spender>` and `arbot contract-source -json -request-file <path> <spender>`. Without code at `safeBlock`, find out whether the batch creates it: its `creates` addresses in step 1, and the `CREATE` and `CREATE2` frames of `arbot simulate -json -trace -request-file <path>`.
   - Shows: code, § 2.1 identification, nonce and balance; the contract name, functions and source that Sourcify verified, with `observedAt` and `verifiedAt` (offchain, § 3.4). Read the source of the functions that the batch calls, for what they pull from the allowance and whether any needs more than the amount, and cite the file and function. A source verified after the proposal is later evidence (§ 3.6).
   - Can't show: who controls the spender, or what a proxy's implementation does: a proxy's ABI has only its own functions.
4. **The Safe's history with the spender and the token**: `arbot executions -all -calls -json -request-file <path>`, `arbot transfers -json -to <spender> -blocks <n> -request-file <path>`, and `arbot transfers -json -in -from <spender> -blocks <n> -request-file <path>`, with `<n>` as in Every Case. For an earlier transaction that granted an approval, `arbot events -json -request-file <path> <txHash>`.
   - Shows: earlier approvals to and calls of the spender, and the sizes of the Safe's earlier approvals of this token, by nonce, with the Safe's own `ExecutionSuccess` and the token's `Approval` event, which name the owner, spender and amount; the token flows between the Safe and the spender. An execution of the request's own transaction in or before `safeBlock` is onchain data (see `agents/detective.md`).
   - Can't show: approvals signed offchain, such as permits, or what the spender did with an allowance beyond the transfers it logged.
5. **Where the amount came from**: `arbot transfers -json -in -blocks <n> -request-file <path>`, and the owners from the `arbot safe` output of Every Case.
   - Shows: the amounts the Safe received before `safeBlock`, with the sender, such as an approval equal to an amount just received from an owner or a counterparty.
   - Can't show: why a transfer was made.
6. **What the batch does with the grant**: `arbot simulate -json -trace -request-file <path>`.
   - Shows: the whole batch on the state at `safeBlock`: each nested call, with its value and selector, in order. Compare the amounts that the calls after the approval use with the approved amount, using decoded arguments from step 1.
   - Can't show: the allowance left after the batch, since a simulation has no state to read back. Record it as a gap if a case turns on it.

For R-4.5 also record the stated interaction: `oracleData`, and what the calls after the approval are (§ 2.5). For R-4.4 also record whether the spender or the token appears in the Safe's history, and any onchain link between the spender and the token, such as a token's logged `Approval` naming the spender.

Record:

- each grant: token, spender or operator, amount, function (R-4.4, R-4.5);
- the token's decimals, supply, the Safe's balance and the allowance at `safeBlock`, and the amount's share of each;
- the spender's code, identification and verified functions, with Sourcify's observation time;
- the Safe's earlier grants to, calls to and transfers with the spender and the token, or that it has none, with the range scanned (§ 2.4);
- for a spender with no code, whether the batch creates it.

Gaps:

- Operator approvals already in place for ERC-721 and ERC-1155 tokens, and approvals signed offchain.
- The allowance after the batch.
- The published attribution of the spender or the token, such as a protocol's documented router addresses (§ 2.7, § 3.4): no `arbot` command. Its creator and age: `arbot creation -json -request-file <path> <address>` shows the block and time it got its code (its age at `safeBlock`), and the creation transaction, sender, caller and deployer when it finds them, as step 3 of `evidence-target-risk.md` describes. It can show an earlier or later incarnation for an account whose code was removed, and shows no creation for a `delegated` or `code-changed` account or one whose creation it can't read.
- The nature and scale of the interaction beyond `oracleData` and the Safe's history, and standard user behavior (§ 2.5, § 2.9).
