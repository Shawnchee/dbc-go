# Meteora DBC Examples in Go

## Overview

This repository contains examples of how to use the Meteora Dynamic Bonding Curve program in Go. Powered by [solana-go](https://github.com/gagliardetto/solana-go).

## Prerequisites

- [Download Go](https://go.dev/doc/install)

## Usage

1. Install dependencies

```bash
go mod tidy
```

2. Run the examples

Before running the examples, you need to:

1. Set the private keys and public keys in the examples.
2. Set the RPC endpoint in the examples.
3. Uncomment the `main()` function in the examples.

```bash
go run examples/<file-name>.go
```

## Examples

- [Create a pool and swap SOL](./examples/create_pool_and_swap_sol.go)
- [Create a pool and swap USDC](./examples/create_pool_and_swap_usdc.go)
- [Claim creator trading fee](./examples/claim_creator_trading_fee.go)
- [Claim partner trading fee](./examples/claim_partner_trading_fee.go)
- [Fetch pool configuration](./examples/get_pool_config.go)
- [Fetch pool fee metrics](./examples/get_pool_fee_metrics.go)
- [Fetch pool](./examples/get_pool.go)
- [Fetch bonding curve progress](./examples/get_bonding_curve_progress.go)
- [Transfer pool creator fee](./examples/transfer_pool_creator_fee.go)

## Generated client

`clients/go` is generated with [Codama](https://github.com/codama-idl/codama) from the program IDL in `idl/dynamic_bonding_curve.json` (version 0.2.2, copied from the TypeScript SDK). Do not edit it by hand.

The Go package is named `dynamic_bonding_curve` but its folder is `clients/go`, so import it with an alias:

```go
import dbc "github.com/MeteoraAg/dbc-go/clients/go"
```

To regenerate it, run this from the repo root (last run with anchor-cli 1.2.1 and Node.js 24.22.0):

```bash
npm ci && anchor codama generate -l go -p clients idl/dynamic_bonding_curve.json
```

`npm ci` installs the Codama versions pinned in `package-lock.json`, so the output is reproducible and anchor does not stop to ask before installing them.

The IDL copy renames one field, `_padding_0` to `_padding_0b` in `MeteoraDammMigrationMetadata`. Without it the generated struct has two `Padding0` fields and does not compile. Field names are not part of the account data, so this is safe.

Known limits:

- `ConfigWithTransferHook` nests the `PoolConfig` account type, so the generated decoder expects a second discriminator and cannot read real accounts.
- Not generated: the pool, event authority and Metaplex metadata PDAs, the fixed pool authority address, events, and the protocol and referral fee percentages.
- Option fields inside structs, `ConfigParameters.TokenSupply` and `PoolFeeParameters.DynamicFee`, are encoded without the Borsh `Some`/`None` byte: a nil value becomes a zero-filled struct and a set value has no `Some` byte, so the program misreads every field after it. With both nil it rejected the config as `DeprecatedMigrationOption`. The cause is `@codama/renderers-go` 2.1.0 (also 3.0.0-rc.0), which leaves out the `bin:"optional"` tag on these fields. Top-level instruction arguments are not affected. The tests encode `create_config2` data themselves for now (`e2e/createconfig_test.go`).
- The IDL is one release behind the program source (0.2.2 against 0.2.3), so `revoke_transfer_hook` and `create_config2_with_transfer_hook` have no builder. The program deployed on mainnet has the same 35 instructions as the IDL and neither of these two, so it matches 0.2.2.

## Swap quote

Package `quote` computes a swap's result offline with the program's integer math and rounding. Pass the decoded pool and config accounts and the current slot and timestamp; no RPC call is made.

```go
q, err := quote.SwapQuote(quote.SwapQuoteParams{
	Pool:             pool,   // *dbc.VirtualPool
	Config:           config, // *dbc.PoolConfig
	SwapBaseForQuote: false,  // buy base with quote
	SwapMode:         quote.ExactIn,
	Amount:           100_000_000,
	SlippageBps:      50,
	CurrentSlot:      slot,
	CurrentTimestamp: unixTime,
})
// q.AmountOut, q.MinimumAmountOut, q.TradingFee, q.ProtocolFee, q.ReferralFee, q.NextSqrtPrice
```

It covers exact-in, partial-fill and exact-out swaps in both directions, both fee collection modes, the linear and exponential fee schedulers, the rate limiter, the dynamic fee, the creator's first swap at the minimum fee, and referral fees. The protocol (20%) and referral (20% of protocol) shares are the program's fixed constants. Slippage bounds round down, as in the TypeScript SDK.

It returns an error instead of an amount when the swap math would fail on chain, or when a mint has a non-zero Token-2022 transfer fee, which it does not compute. It does not check account-level rules such as balances, the pool and config pairing, or the instructions sysvar that rate-limited and first swaps must pass.

## Tests

Tests that need a local validator are behind the `integration` build tag, so plain `go test ./...` does not build or run them.

```bash
go test ./...                     # no validator needed
go test -tags integration ./...   # starts solana-test-validator
```

The integration tests need `solana-test-validator` on your `PATH` (tested with Agave 3.1.10). Each test starts its own validator on free local ports with a fresh ledger, funds a new keypair, and stops the validator when the test ends. Nothing connects to devnet or mainnet. If a test run is killed before it cleans up (a panic or `-timeout`), stop the leftover validator with `pkill solana-test-validator`.

The validator loads these program binaries from `internal/testvalidator/testdata`, dumped from mainnet on 2026-12-02 (UTC) at slot 476629716:

| File | Program | Last deployed in slot | SHA-256 |
| --- | --- | --- | --- |
| `dynamic_bonding_curve.so` | `dbcij3LWUppWqq96dh6gJWwBifmcGfLSB5D4DuSMaqN` | 457502600 | `e2bfc853c1a1778dd8ee40ea9a0f3edf5587442360c57c685e7e3024ad0cad47` |
| `metaplex.so` | `metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s` | 380725176 | `31f0a627dba051a938de650464e55cc5397a4be0fd496929c1f9cf02fe5e9011` |

To check or refresh them:

```bash
cd internal/testvalidator/testdata
shasum -a 256 -c programs.sha256
solana program dump -um dbcij3LWUppWqq96dh6gJWwBifmcGfLSB5D4DuSMaqN dynamic_bonding_curve.so
solana program dump -um metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s metaplex.so
shasum -a 256 *.so > programs.sha256
```

### Quote test vectors

`quote/testdata/swap_quote_vectors.json` holds swap results computed by the program's own Rust quote functions (program commit `3bde880`, whose swap math is unchanged since release 0.2.2) on the two mainnet pool fixtures in that repo and on copies with other fee settings. `go test ./quote` checks every field against them. To regenerate:

```bash
git clone https://github.com/MeteoraAg/dynamic-bonding-curve /tmp/dbc && git -C /tmp/dbc checkout 3bde880
cd quote/testdata/goldengen
cargo run --release --locked -- /tmp/dbc/dynamic-bonding-curve-sdk/fixtures > ../swap_quote_vectors.json
```
