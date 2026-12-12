# Evidence for R-4.3

Run these steps after the steps that every case runs (see `agents/detective.md`). R-4.3: the transaction sends value to a target outside the expected target set (§ 2.4). The evidence is who receives value, and the Safe's onchain history with each recipient. The recipient of an ERC-20 transfer is the target, and the token is an intermediate contract. Run steps 3 to 6 for each recipient.

Past rulings turned on a link between the recipient and the Safe that the first reports left unchecked. Check each of these, and write the answer in the words of steps 4 and 5, with its scope, so that "never" is never written for "not in the blocks scanned". State every negative ("no transfer", "in no execution", "no log") with its scope, per source, as the output prints it: for `arbot links`, the `range` and `fromCreation`; for `arbot executions -all`, `history.scanned`, whether `history.complete` is true, and the `missingNonces`. Executions have their data and decoded calls only for the rows that `arbot` decoded (`transaction` isn't null): a negative drawn from executions covers those rows only, and a history that isn't `complete`, or an unknown transaction, limits every negative drawn from it. A failed execution still uses its nonce and can pay a gas refund, so it isn't a link by itself.

1. **The recipients**: the calls file.
   - Shows: each call's `value`, and the recipient and amount of each decoded token call such as `transfer` and `transferFrom`.
   - Can't show: a recipient that the called contract picks, or one in an argument that isn't decoded. Run step 6 for what is sent, and record the rest as a gap.
2. **Each token**: `arbot account -json -request-file <path> <token>`.
   - Shows: the name, symbol, decimals and total supply that the contract returns, and the Safe's balance, at `safeBlock`. These are what the contract claims: name the token by its address.
   - Can't show: whether the token is what its name suggests.
3. **Each recipient**: `arbot account -json -request-file <path> <recipient>`. If it is a Safe, `arbot safe -json -address <recipient> -request-file <path>`, and the Safe's owners from the `arbot safe` output of Every Case.
   - Shows: code hash and size, native balance, nonce, and the recipient's owners if it is a Safe. Record whether the recipient is an owner of the Safe, and which owners the two Safes share. The ruling on `0x8b83aa12d81c160fc8f1b2dd5af6e4f8032e61a6b648ff9e2cdb80f6570c3b2d` gave shared owners no weight, so record them as a fact only.
   - Can't show: who controls the recipient, or its history with other accounts.
4. **The Safe's history with the recipient**: `arbot links -json -request-file <path> <recipient>`, which reads the transfers of the last 100,000 blocks. If its `fromCreation` is false and the Safe's whole history, the `<n>` of Every Case, is at most 500,000 blocks, run it again with `-blocks <n>`, so that a link soon after the Safe's creation isn't missed: the transfer that decided `0x3d837c9e…` was 114,883 blocks before its Safe block. Otherwise, or if that run fails, state the scope as `range` has it.
   - Shows: the ERC-20 transfers from the Safe to the recipient (`transfersOut`), the ERC-20 transfers and native `SafeReceived` events from the recipient to the Safe (`transfersIn`), both read from the logs, and each execution of the Safe whose transaction names the recipient as `to`, refund receiver or gas token, or anywhere in its data (`executions`, with `fields`), by nonce. `range` says which blocks the transfers cover, and `fromCreation` whether it starts at the Safe's creation: the range excludes the earlier blocks, where what was sent to the Safe's address before it had code is, and includes the creation block, which can have transfers from before the deployment. Each execution has `success`, and `proposal` if it is the request's own transaction: a failed execution's inner call reverted (the Safe can still have paid a refund), and the request's own transaction isn't a prior link (see `agents/detective.md`). The executions are all those up to `safeBlock` from the Safe Transaction Service (offchain, § 3.4, confirmed onchain), with `history.complete`, `missingNonces` and `creation`. `unchecked` lists executions whose transaction no source has: name them, since they may involve the recipient. Any contract can log a `Transfer`, so name the token.
   - Can't show: native currency or ERC-721 sent out, native currency that reached the Safe without a `SafeReceived` event, or executions by modules. `transfersOut` lists every `Transfer` event with the Safe as sender, including those that a holder of an allowance moved, so it can't show that the Safe made the transfer. A match in `data` is 20 bytes equal to the address, so read the decoded calls with `arbot executions -all -calls -json -request-file <path>` to see where. If `fromCreation` is false, write the range, not "never": the default range is the last 100,000 blocks, so a transfer before it isn't listed.
5. **The logs of the Safe's transactions**: `arbot events -json -request-file <path> <txHash>` for the creation transaction if `history.creation.txHash` is known (if it isn't, record that as a gap) and for the transaction of each execution in `arbot executions -all -json -request-file <path>`. Then `arbot transfers -json -in -blocks <n> -request-file <path>` for every inflow, with `<n>` as defined in Every Case, and `arbot events` for each inflow transaction, first the one that brought the amount the request forwards (the same token and amount), then the others. If there are too many to read, say which were read and which weren't.
   - Shows: for each transaction, whether the recipient's address appears in a log's emitter, topics or data, and its `from` and `to`. Record whether the sender is an owner of the Safe or of the recipient.
   - Can't show: logs that aren't well-known events are printed undecoded. A transaction after `safeBlock` fails.
6. **What the transaction sends**, if a recipient isn't in the call data: `arbot simulate -json -trace -request-file <path>`.
   - Shows: the transaction run on the state at `safeBlock`, every nested call and its value.
   - Can't show: the effects of the executed transaction. If a node doesn't serve traces, `trace.available` is `false` with a `reason`: record it as a gap.

Record:

- each recipient, what it receives, and the token's address, decimals and claimed symbol (R-4.3);
- each recipient's code, nonce, balance and owners;
- the answers of steps 4 and 5: each earlier execution, transfer or log that involves a recipient, by nonce, block and transaction, or that none does, with the source and the range;
- the Safe's earlier payments to first-time recipients (§ 2.4, § 2.9);
- recipients that share their first and last characters with an address in the Safe's history (owners, executions' targets, transfer counterparties), as a derived fact from the addresses `arbot` printed, listing the accounts compared (address poisoning).

Gaps:

- Native currency sent out of the Safe, and ERC-721 transfers: `arbot transfers` doesn't list them.
- Native currency, and ERC-20 transfers, sent to the Safe's address before it had code (a counterfactual Safe): they are in blocks before the creation block, which the scans exclude, or in the creation block, which they include.
- The recipient's own history, creator and age, and who owns it: no `arbot` command.
- Standard user behavior for comparable transactions (§ 2.9) and public labels (§ 2.7): no `arbot` command.
