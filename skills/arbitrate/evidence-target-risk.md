# Evidence for R-4.6

Run these steps after the steps that every case runs (see `agents/detective.md`). R-4.6: the transaction interacts with a target where admissible evidence supports a reasonable finding that it is malicious, compromised, exploited or otherwise high-risk (§ 2.7, § 3.8). The evidence is every account the transaction reaches, what each is, and what the transaction does with it. Past rulings turned on whether a target was verified, created by the Safe itself, or used before.

1. **The accounts the transaction calls**: the calls file.
   - Shows: every call, its account's code hash, size and § 2.1 identification, its decoded function, and the `creates` address of each CreateCall deployment, which is arithmetic over onchain data, not a deployment the chain shows.
   - Can't show: the accounts that the called contracts call in turn (step 5).
2. **Each account**: `arbot account -json -request-file <path> <address>`, for each target, each address that a call passes, and each created address.
   - Shows: code, identification, balance and nonce at `safeBlock`. A created address without code at `safeBlock` doesn't exist yet. For a token, the Safe's balance, and with `-spender <address>` the Safe's allowance: whether the Safe could send the target anything.
   - Can't show: who deployed it, or when (step 3).
3. **Each target's creation**: `arbot creation -json -request-file <path> <address>`, for each called contract that isn't identified under § 2.1 and that the Safe didn't create in a separate, earlier execution, confirmed by its threshold.
   - Shows: the block and time at which the account got its code, so its age at `safeBlock`, the last block before the proposal (compare with `safeBlockTime`), and when `arbot` finds the creation transaction, its sender, caller and deployer (the caller is the account that made the call that deploys, such as a Safe that called a factory), and whether it was a `CREATE` or `CREATE2`, with its `source`: `derived` is read from the call data of the block's transactions when no trace is available: the address proves the deployer, and the receipt and Safe checks bind the transaction. Compare the sender, the caller and the deployer with the Safe's owners from the `arbot safe` output of Every Case: that is a fact for the case. The sender of an `execTransaction` only submitted it: the owners of the caller Safe authorized it. The deployer is often a public factory such as `0x4e59…956c`. The bisection can land on an earlier or a later incarnation of an account whose code was removed and came back, so its age isn't proven. A `delegated` account is an EOA with code that points to another contract (read the delegate with `arbot account`), and `code-changed` has no age: record both as that. If no transaction is found, `creation.reason` says why.
   - Can't show: who controls the deployer, or what the code was meant to do. A contract that the proposed transaction itself creates may have no code at `safeBlock`, or have it if the request's own execution is onchain in or before `safeBlock`: weigh it on the order of the calls and on a non-reverted `CREATE` or `CREATE2` frame of the simulation (step 5) before the call that uses it, as past rulings did. `creates` in the calls file is address arithmetic only. Without a transaction, such as on a node that doesn't serve traces, the creator is unknown: record it as a gap, not as "not an owner". A failed request fails the command: run it again later, and say so in the gap if it fails again.
4. **Each contract's code**: `arbot signatures -json -request-file <path> <address>`, then `arbot contract-source -json -request-file <path> <address>`, or with `-file <path>` one file.
   - Shows: whether Sourcify verified the code at `safeBlock`, with the functions, source, `observedAt`, `verifiedAt`, contract name and compiler (offchain, § 3.4). Read the functions that the transaction calls, for their access control, such as one that accepts calls only from the Safe, and cite the file and function. A contract verified after the proposal is later evidence (§ 3.6). Count the addresses of the route that are verified and those that aren't.
   - Can't show: an unverified contract's functions, or a proxy's implementation.
5. **What the transaction does**: `arbot simulate -json -trace -request-file <path>`.
   - Shows: the batch run in order on the state at `safeBlock`: whether it returns or reverts, with the decoded revert error, every nested call (the route through other contracts), and every `CREATE` and `CREATE2` frame with the created address, the creator, and the init code hash.
   - Can't show: the runtime code that a creation deploys, or the effects of the executed transaction. If a node doesn't serve traces, `trace.available` is `false` with a `reason`, so what the call does isn't established: record it as a gap.
6. **The Safe's history with the targets**: `arbot executions -all -calls -json -request-file <path>`, and for an earlier transaction whose logs matter, such as one that created a target, `arbot events -json -request-file <path> <txHash>`.
   - Shows: earlier executions that call the same targets or pass the same addresses, by nonce, with the same functions, and whether the Safe created a target in an earlier transaction (`creates`, and the creation events). A target created in an earlier transaction that the Safe executed is a fact for § 2.4. A target created in the same batch has no such history.
   - Can't show: other accounts' use of the targets. Any contract can log a well-known event, so the emitter matters.
7. **Token flows**, if the case turns on what moved between the Safe and a target: `arbot links -json -request-file <path> <target>`, as in step 4 of `evidence-value-recipient.md`: the default range is the last 100,000 blocks, and a larger `-blocks` only if the case turns on an older link.

Record:

- every account the transaction reaches, by call, nested call, argument and creation, with its code, identification and nonce at `safeBlock`;
- what Sourcify verified for each, the functions that the transaction calls and their access control, with Sourcify's observation and verification times;
- the simulation's result, reverts, and the contracts it creates with their init code hashes;
- the Safe's earlier interactions with each target, and who created it, if an execution shows it;
- for each target that the Safe didn't create, the block and time of its creation, its age at `safeBlock`, and its creation transaction, sender, caller and deployer, or that `arbot creation` found none, with the reason, and whether the sender, the caller or the deployer is an owner of the Safe, or the Safe itself.

Gaps:

- No public security flags were checked (§ 2.7): no `arbot` command reads them. Record this for every target in every R-4.6 case. It isn't decisive by itself: `0xcbfadf6b…` and `0x8581d6d5…` were ruled secure on a bare vote with no flag lookup, and `0x6eedd07c…` was ruled secure after it found that a sentinel's AML label on a token didn't establish that the token was malicious. Record it as decisive only when the case turns on a specific flag.
- The runtime code of each contract the transaction creates: no `arbot` command shows it.
- Where the code of a target that the Safe didn't create is published or documented: no `arbot` command.
- Calls to view functions that the transaction doesn't make, such as a contract's `owner()`.
