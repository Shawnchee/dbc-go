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
- Option fields inside structs, `ConfigParameters.TokenSupply` and `PoolFeeParameters.DynamicFee`, are encoded without the Borsh `Some`/`None` byte: a nil value becomes a zero-filled struct and a set value has no `Some` byte, so the program misreads every field after it. With both nil it rejected the config as `DeprecatedMigrationOption`. The cause is `@codama/renderers-go` 2.1.0 (also 3.0.0-rc.0), which leaves out the `bin:"optional"` tag on these fields. Top-level instruction arguments are not affected. `client.CreateConfig` encodes the `create_config2` data itself with copies of these types that carry the tag (`client/config.go`); a unit test fails if the copies drift from the generated field list.
- The IDL is one release behind the program source (0.2.2 against 0.2.3), so `revoke_transfer_hook` and `create_config2_with_transfer_hook` have no builder. The program deployed on mainnet has the same 35 instructions as the IDL and neither of these two, so it matches 0.2.2.

## Client

Package `client` builds instructions and reads accounts. Each method finds the accounts its instruction needs (PDAs, token accounts, each mint's token program) and returns instructions; you set the blockhash, sign and send.

```go
import "github.com/MeteoraAg/dbc-go/client"

c, err := client.NewDbcClient("https://api.devnet.solana.com")

ix, err := c.CreateConfig(ctx, client.CreateConfigParams{Config: cfgKey, FeeClaimer: partner, LeftoverReceiver: partner, QuoteMint: solana.WrappedSol, Payer: payer, Parameters: params})
ixs, err := c.CreatePool(ctx, client.CreatePoolParams{Config: cfgKey, BaseMint: mintKey, Creator: creator, Payer: payer, Name: "Token", Symbol: "TKN", URI: uri})

q, err := c.SwapQuote(client.SwapQuoteParams{ConfigAddress: cfgKey, SwapQuoteParams: quote.SwapQuoteParams{Pool: pool, Config: cfg, SwapMode: quote.ExactIn, Amount: 100_000_000, SlippageBps: 50, CurrentSlot: slot, CurrentTimestamp: now}})
ixs, err = c.Swap(ctx, client.SwapParams{Pool: poolKey, Config: cfgKey, Owner: trader, SwapMode: quote.ExactIn, Amount: 100_000_000, Limit: q.MinimumAmountOut})
```

| Method | Returns | Reads over RPC |
| --- | --- | --- |
| `CreateConfig` | `create_config2` | nothing |
| `CreatePool` | `initialize_virtual_pool_with_spl_token` | config, quote mint |
| `SwapQuote` | quote, no instruction | nothing |
| `Swap` | create token accounts, wrap SOL if buying with wSOL, `swap2` | pool, config, both mints |
| `ClaimCreatorTradingFee`, `ClaimPartnerTradingFee` | create token accounts, claim | pool, config, both mints |
| `TransferPoolCreator` | `transfer_pool_creator` | pool |
| `GetPool`, `GetPoolConfig`, `GetPoolFeeMetrics` | decoded accounts | the account |

Notes:

- `Swap` uses `swap2` for all three modes, reads each mint's owner to pick SPL Token or Token-2022, passes the DBC program ID when there is no referral, and always passes the instructions sysvar (rate-limited swaps need it; other swaps ignore it). It fails with `ErrPoolConfigMismatch` if the pool belongs to another config. Wrapped SOL received or left over stays wrapped (the TypeScript SDK closes the account to unwrap; we leave that to the caller).
- `Swap` reads the pool, so it cannot build the creator's first swap at the minimum fee, which the program only grants when the pool's initialize instruction is earlier in the same transaction.
- `CreatePool` supports configs with an SPL Token base mint only; others return `ErrUnsupported`.
- Quote mints that need a token badge: pass it as `TokenBadge` to `CreateConfig` and `CreatePool`.
- Reads use `confirmed` commitment.

### Original functions

The original `instructions` builders and reads, the `common` account structs and the `helpers` decoders still work with the same signatures, and are marked `Deprecated` in favour of `client`. Tests check that each original builder produces the same instruction as the generated builder, that the original decoders place every byte of current accounts and agree with the generated decoders on every field with the same name, and that the original reads return the same values as the client on a local validator.

| Original limitation | Where it is solved | Original function |
| --- | --- | --- |
| Swap passes SPL Token for both mints | `DbcClient.Swap` reads each mint's owner | `instructions.Swap` has no RPC access, so it cannot look the owner up without a new signature; it still passes SPL Token |
| Swap requires a referral account | `DbcClient.Swap` takes an optional referral and passes the DBC program ID when absent | pass the DBC program ID as `referralTokenAccount` |
| Hand-written account structs | `DbcClient.GetPool` and `GetPoolConfig` return the generated structs | `common.Pool` and `common.PoolConfig` remain; fields added since sit in their padding, and `ProtocolFeePercent` and `ReferralFeePercent` read padding (the program uses fixed values) |

`instructions.Swap` also uses the legacy exact-in `swap` instruction and passes no instructions sysvar, so it fails for buys while a pool's rate limiter is active, and it marks the payer writable where the IDL does not.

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

It returns an error instead of an amount when the swap math would fail on chain, or when a mint has a non-zero Token-2022 transfer fee, which it does not compute. It does not check account-level rules such as balances. `DbcClient.SwapQuote` wraps it and also checks that the pool belongs to the config.

## Tests

Tests that need a local validator are behind the `integration` build tag, so plain `go test ./...` does not build or run them.

```bash
go test ./...                     # no validator needed
go test -tags integration ./...   # starts solana-test-validator
```

The integration tests need `solana-test-validator` on your `PATH` (tested with Agave 3.1.10). Each test starts its own validator on free local ports with a fresh ledger, funds a new keypair, and stops the validator when the test ends. Nothing connects to devnet or mainnet. If a test run is killed before it cleans up (a panic or `-timeout`), stop the leftover validator with `pkill solana-test-validator`.

CI (`.github/workflows/ci.yml`) runs on every pull request and every push to `main`: build, `go vet` with and without the `integration` tag, govulncheck, and `go test -tags integration ./...`. It installs only `solana-test-validator` from the Agave 3.1.10 Linux release, checked against a pinned SHA-256, and caches it between runs.

Every swap test passes the quote as the limit, then quotes the pre-swap pool again at the slot and block time the transaction landed in (`getTransaction`) and checks the trader's and both vaults' balances, the pool's reserves, trading, protocol and referral fees, and the next sqrt price against that quote exactly.

- `TestClient` runs every client method on one validator: buys and sells in all three modes, with and without a referral, a partial fill clipped at the migration price, and a pool with a Token-2022 base mint (created with the generated builder, since `CreatePool` builds SPL Token mints only).
- `TestSwapMatrix` gives each fee setup its own config and pool: fees in the output token (all modes both ways, referral both ways); a fee that drops every slot or second, so swaps land at a different fee than the one quoted when sending; linear and exponential fee schedulers in period 0, mid-schedule and past the last period; the dynamic fee rising over three quick buys up to its volatility cap, and its references moving after the filter period; and the minimum first-swap fee for a buy in the pool's creation transaction, in all three modes (`Swap` cannot build it, see above), where the same buy without the instructions sysvar, with a referral, or in a later transaction pays the full fee.
- `TestRateLimiter` swaps on a rate-limiter pool cloned unedited from mainnet: the program rejects both new rate-limiter configs and new pools on existing ones (`DeprecatedBaseFeeMode`). It applies the limiter to buys while the current slot is at most `activation_point + max_limiter_duration`, with no lower bound, so on a fresh validator (slot near 0, far below the pool's mainnet activation slot) the pool is inside its window. Buys of 0.005, 0.01, 0.03 and 0.1 SOL pay 1%, 1%, 62% and 87.9%, each equal to the quote; exact-out and partial-fill buys match too; a sell pays the flat 1% cliff fee; and a buy without the instructions sysvar fails with `FailToValidateSingleSwapInstruction`, while the same buy with it lands. Mainnet cannot reach this state: there the pool's window ended after slot 437919098. The accounts and the program are unchanged; the validator's clock simply starts earlier than the pool's own creation slot.

Not covered on the validator: token badges, because creating a real badge needs an operator that Meteora's admin approves, so a local badge would be hand-made state.

`internal/testvalidator/testdata/ratelimiter` holds the cloned accounts as `solana account` JSON dumps (public on-chain data, no keys), loaded at genesis with `--account-dir`. They were dumped from mainnet on 2026-12-06 (UTC) between slots 478009128 and 478009141:

| Account | Address |
| --- | --- |
| Pool | `4ci1MpifZAsgWFwDLnedjYDHwJa9Stoj5ckdZLciDYPP` |
| Config | `qa4X1vatUZsEqCeRPMQ51gJ1LGgzCR96UyNgESJnqgL` |
| Base mint (SPL Token) | `Epzs8v7xsbvS9kZAU5fyCyWrv7febvzG8N1atp13oone` |
| Base vault | `2BmY4Xy3cE2Nug7q7aWDpZ5PQ1PW5yFZ2HVLsEM2z1uH` |
| Quote vault (wrapped SOL) | `CmFSWrez7kg5AkqTQyj6XYx2t8AY4RtufwX5rp3Xugv` |

To refresh them:

```bash
cd internal/testvalidator/testdata/ratelimiter
for a in 4ci1MpifZAsgWFwDLnedjYDHwJa9Stoj5ckdZLciDYPP qa4X1vatUZsEqCeRPMQ51gJ1LGgzCR96UyNgESJnqgL \
  Epzs8v7xsbvS9kZAU5fyCyWrv7febvzG8N1atp13oone 2BmY4Xy3cE2Nug7q7aWDpZ5PQ1PW5yFZ2HVLsEM2z1uH \
  CmFSWrez7kg5AkqTQyj6XYx2t8AY4RtufwX5rp3Xugv; do
  solana account -um $a --output json --output-file $a.json
done
```

The pool is live on mainnet, so a refresh may move its price or migrate it; the expected fees in `TestRateLimiter` may then need updating.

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
