# Evidence for R-4.0, R-4.1 and R-4.2

Run these steps after the steps that every case runs (see `agents/detective.md`). R-4.0: the chain is one that Article I lists, and the address is a Safe under § 2.1 at proposal time. R-4.1: the transaction doesn't modify a Safe setting (§ 2.10) outside an allowed exception. R-4.2: it makes no delegate call that changes a storage slot of the Safe, other than in the `signedMessages` mapping. Collect the calls and the code they reach. The two formally verified properties in `agents/detective.md` need no evidence.

1. **The Safe and its calls**: the calls file.
   - Shows: the chain ID (Article I); the Safe's code hash, `proxyVersion`, `singleton` and `singletonVersion`, which make it a Safe under § 2.1 only if both versions are set; each call with its operation, whether its account is the Safe (`self`), the § 2.1 contract its account is, its decoded function, and the address that a CreateCall call would deploy (`creates`).
   - Can't show: what a delegate call to a contract other than a § 2.1 MultiSend does to the Safe's storage. A function that isn't decoded is a gap.
2. **The Safe's settings**: the `arbot safe` output of Every Case. For a setting that a call changes, also `arbot safe -json -block <block> -request-file <path>` for an earlier block of the Safe's history, and compare.
   - Shows: owners, threshold, nonce, modules, fallback handler, guard and module guard at the block (§ 2.10). For an account that isn't a § 2.1 Safe it fails with the reason, which is a fact for R-4.0.
   - Can't show: the settings after the transaction.
3. **Each delegate call's target**, other than a § 2.1 MultiSend: `arbot account -json -request-file <path> <target>`, `arbot signatures -json -request-file <path> <target>`, and `arbot contract-source -json -request-file <path> <target>`.
   - Shows: the target's code and identification, and the functions and source that Sourcify verified, with its `observedAt` (offchain, § 3.4). Read the verified source for what the called function writes to storage, and cite the file and function.
   - Can't show: the writes of an unverified contract. A contract verified after the proposal is later evidence (§ 3.6).
4. **What the transaction does**: `arbot simulate -json -trace -request-file <path>`.
   - Shows: the whole transaction, delegate calls included, on the state at `safeBlock`: whether it returns or reverts, every nested call, and every contract it creates.
   - Can't show: which storage slots a delegate call writes, the effects of the executed transaction, or the signatures, nonce, guard and gas checks.

Record:

- the chain ID, the Safe's versions, or why it has none (R-4.0);
- each call to the Safe itself with its function and arguments, and each delegate call with its target and what the target's verified source writes (R-4.1, R-4.2);
- the Safe's settings at `safeBlock`, and any earlier change that bears on a call.

Gaps:

- The storage writes of a delegate call to an unverified target: no `arbot` command reports them (R-4.2).
- The settings after the transaction, which aren't evidence.
