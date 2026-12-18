# Evidence for R-4.3

Run these steps after the steps that every case runs (see `agents/detective.md`). R-4.3: the transaction sends value to a target outside the expected target set (§ 2.4). The evidence is who receives value, and the Safe's onchain history with each recipient. The recipient of an ERC-20 transfer is the target, and the token is an intermediate contract. Run steps 3 to 8 for each recipient.

Past rulings turned on a link between the recipient and the Safe that the first reports left unchecked. Check each of these, and write the answer in the words of steps 4 to 7, with its scope, so that "never" is never written for "not in the blocks scanned". State every negative ("no transfer", "in no execution", "no log") with its scope, per source, as the output prints it: for `arbot transfers`, `fromBlock` to `toBlock`; for `arbot executions -all`, `history.scanned`, whether `history.complete` is true, and the `missingNonces`. Executions have their data and decoded calls only for the rows that `arbot` decoded (`transaction` isn't null): a negative drawn from executions covers those rows only, and a history that isn't `complete`, or an unknown transaction, limits every negative drawn from it. A failed execution still uses its nonce and can pay a gas refund, so it isn't a link by itself.

1. **The recipients**: the calls file.
   - Shows: each call's `value`, and the recipient and amount of each decoded token call such as `transfer` and `transferFrom`.
   - Can't show: a recipient that the called contract picks, or one in an argument that isn't decoded. Run step 8 for what is sent, and record the rest as a gap.
2. **Each token**: `arbot account -json -request-file <path> <token>`.
   - Shows: the name, symbol, decimals and total supply that the contract returns, and the Safe's balance, at `safeBlock`. These are what the contract claims: name the token by its address.
   - Can't show: whether the token is what its name suggests.
3. **Each recipient**: `arbot account -json -request-file <path> <recipient>`. If it is a Safe, `arbot safe -json -address <recipient> -request-file <path>`, and the Safe's owners from the `arbot safe` output of Every Case.
   - Shows: code hash and size, native balance, nonce, and the recipient's owners if it is a Safe. Record whether the recipient is an owner of the Safe, and which owners the two Safes share. The ruling on `0x8b83aa12d81c160fc8f1b2dd5af6e4f8032e61a6b648ff9e2cdb80f6570c3b2d` gave shared owners no weight, so record them as a fact only.
   - Can't show: who controls the recipient, or its history with other accounts.
4. **The Safe's executions**: `arbot executions -all -calls -json -request-file <path>`.
   - Shows: every Safe transaction executed up to `safeBlock`, from the Safe Transaction Service (offchain, § 3.4, confirmed onchain by receipts), with its data and decoded calls for the rows that `arbot` decoded (`transaction` isn't null), and the rest listed as unknown; whether the history is `complete`, its `missingNonces` and `rejected` listings; and `history.creation`, the block and transaction where the Safe got its code. State whether the recipient's address is the `to`, or appears in the data or decoded calls, of each execution, by nonce.
   - Can't show: executions by modules. List missing nonces as a gap.
5. **Transfers out of the Safe**: `arbot transfers -json -to <recipient> -blocks <n> -request-file <path>`, with `<n>` as in Every Case, so that the scan starts at the Safe's creation block. It excludes earlier blocks, and it can include transfers in the creation block that came before the Safe had code.
   - Shows: ERC-20 `Transfer` events from the Safe to the recipient, in the range printed (`fromBlock` to `toBlock`).
   - Can't show: native currency or ERC-721 sent out. A token holder with an allowance can move tokens without the Safe making a transaction.
6. **Transfers into the Safe from the recipient**: `arbot transfers -json -in -from <recipient> -blocks <n> -request-file <path>`, with the same `<n>`. Read the logs: don't rely on `arbot executions -all` or the Service's listing alone, which can miss a transfer in a block it doesn't list.
   - Shows: ERC-20 `Transfer` events to the Safe from the recipient, and native `SafeReceived` events with the sender. Any contract can log a `Transfer`, so name the token.
   - Can't show: native currency that reached the Safe without a `SafeReceived` event, such as before its address had code.
7. **The logs of the Safe's transactions**: `arbot events -json -request-file <path> <txHash>` for the creation transaction if `history.creation.txHash` is known (if it isn't, record that as a gap) and for the transaction of each execution of step 4. Then `arbot transfers -json -in -blocks <n> -request-file <path>` for every inflow, and `arbot events` for each inflow transaction, first the one that brought the amount the request forwards (the same token and amount), then the others. If there are too many to read, say which were read and which weren't.
   - Shows: for each transaction, whether the recipient's address appears in a log's emitter, topics or data, and its `from` and `to`. Record whether the sender is an owner of the Safe or of the recipient.
   - Can't show: logs that aren't well-known events are printed undecoded. A transaction after `safeBlock` fails.
8. **What the transaction sends**, if a recipient isn't in the call data: `arbot simulate -json -trace -request-file <path>`.
   - Shows: the transaction run on the state at `safeBlock`, every nested call and its value.
   - Can't show: the effects of the executed transaction. If a node doesn't serve traces, `trace.available` is `false` with a `reason`: record it as a gap.

Record:

- each recipient, what it receives, and the token's address, decimals and claimed symbol (R-4.3);
- each recipient's code, nonce, balance and owners;
- the answers of steps 4 to 7: each earlier execution, transfer or log that involves a recipient, by nonce, block and transaction, or that none does, with the source and the range;
- the Safe's earlier payments to first-time recipients (§ 2.4, § 2.9);
- recipients that share their first and last characters with an address in the Safe's history (owners, executions' targets, transfer counterparties), as a derived fact from the addresses `arbot` printed, listing the accounts compared (address poisoning).

Gaps:

- Native currency sent out of the Safe, and ERC-721 transfers: `arbot transfers` doesn't list them.
- Native currency, and ERC-20 transfers, sent to the Safe's address before it had code (a counterfactual Safe): they are before the creation block, which the scans don't reach.
- The recipient's own history, creator and age, and who owns it: no `arbot` command.
- Standard user behavior for comparable transactions (§ 2.9) and public labels (§ 2.7): no `arbot` command.
