# dbc-go

Go SDK for Meteora's Dynamic Bonding Curve (DBC) program: create configs and pools, quote swaps offline, swap, and claim fees.

- Program: `dbcij3LWUppWqq96dh6gJWwBifmcGfLSB5D4DuSMaqN` (same address on mainnet and devnet)
- Built on [solana-go](https://github.com/gagliardetto/solana-go) v1.26.0

## Install

```bash
go get github.com/MeteoraAg/dbc-go
```

Needs Go 1.26 or later. Until this is merged upstream, point the module at the fork:

```bash
go mod edit -replace github.com/MeteoraAg/dbc-go=github.com/Shawnchee/dbc-go@<commit>
go mod tidy
```

## Set up the client

```go
import "github.com/MeteoraAg/dbc-go/client"

c, err := client.NewDbcClient("https://api.devnet.solana.com")
```

Methods return instructions, not transactions. Each one finds the PDAs, token accounts and token programs it needs. You set the blockhash, sign and send.

## Methods

```go
// New config. The config keypair signs.
ix, err := c.CreateConfig(ctx, client.CreateConfigParams{
	Config: configKey, FeeClaimer: partner, LeftoverReceiver: partner,
	QuoteMint: solana.WrappedSol, Payer: payer, Parameters: params, // dbc.ConfigParameters
})

// New pool. The config's token type picks SPL Token or Token-2022. The base mint keypair signs.
ixs, err := c.CreatePool(ctx, client.CreatePoolParams{
	Config: configKey, BaseMint: mintKey, Creator: creator, Payer: payer,
	Name: "Token", Symbol: "TKN", URI: "https://example.com/token.json",
})

// Quote offline, then swap with the quote's limit.
q, err := c.SwapQuote(client.SwapQuoteParams{
	ConfigAddress: configKey,
	SwapQuoteParams: quote.SwapQuoteParams{
		Pool: pool, Config: config, // from GetPool and GetPoolConfig
		SwapBaseForQuote: false,    // false = buy, true = sell
		SwapMode: quote.ExactIn, Amount: 100_000_000, SlippageBps: 50,
		CurrentSlot: slot, CurrentTimestamp: unixTime,
	},
})
ixs, err = c.Swap(ctx, client.SwapParams{
	Pool: poolKey, Config: configKey, Owner: trader,
	SwapMode: quote.ExactIn, Amount: 100_000_000, Limit: q.MinimumAmountOut,
})

// Fees and creator.
ixs, err = c.ClaimCreatorTradingFee(ctx, client.ClaimCreatorTradingFeeParams{Pool: poolKey, Creator: creator, MaxBaseAmount: math.MaxUint64, MaxQuoteAmount: math.MaxUint64})
ixs, err = c.ClaimPartnerTradingFee(ctx, client.ClaimPartnerTradingFeeParams{Pool: poolKey, FeeClaimer: partner, MaxBaseAmount: math.MaxUint64, MaxQuoteAmount: math.MaxUint64})
ix, err = c.TransferPoolCreator(ctx, client.TransferPoolCreatorParams{Pool: poolKey, Creator: creator, NewCreator: newCreator})

// Reads.
pool, err := c.GetPool(ctx, poolKey)               // *dbc.VirtualPool
config, err := c.GetPoolConfig(ctx, configKey)     // *dbc.PoolConfig
metrics, err := c.GetPoolFeeMetrics(ctx, poolKey)  // unclaimed and total fees
```

| Method | Builds | Reads over RPC |
| --- | --- | --- |
| `CreateConfig` | `create_config2`, every setting the program takes | nothing |
| `CreatePool` | `initialize_virtual_pool_with_spl_token` or `initialize_virtual_pool_with_token2022` | config, quote mint |
| `SwapQuote` | a quote, no instruction | nothing |
| `Swap` | token accounts, SOL wrap when buying with wSOL, `swap2` | pool, config, both mints |
| `ClaimCreatorTradingFee`, `ClaimPartnerTradingFee` | token accounts, claim | pool, config, both mints |
| `TransferPoolCreator` | `transfer_pool_creator` | pool |
| `GetPool`, `GetPoolConfig`, `GetPoolFeeMetrics` | decoded accounts | the account |

### Quote

`SwapQuote` uses the program's own integer math and rounding, so it gives the same result as the swap. It takes the slot and timestamp, so it never calls RPC. It covers:

- exact in, exact out and partial fill, buys and sells
- linear and exponential fee schedulers, the rate limiter (existing pools only), the dynamic fee
- fees in the quote token or the output token
- the lower fee on the first swap in the pool's creation transaction, when the config enables it
- with or without a referral

It returns the amounts in and out, min out or max in after slippage, the trading, protocol and referral fees, and the next sqrt price. If a pool uses something it can't price, such as a non-zero Token-2022 transfer fee, it returns an error, never an approximate amount.

### Notes

- `Swap` picks SPL Token or Token-2022 per mint, passes the DBC program ID when there's no referral, and always adds the instructions sysvar (rate-limited and first swaps need it).
- `Swap` and `SwapQuote` fail with `ErrPoolConfigMismatch` if the pool isn't on that config.
- `Swap` reads the pool, so it can't build that first swap inside the pool creation transaction.
- `CreatePool` builds SPL Token and Token-2022 base mints. Transfer-hook configs return `ErrUnsupported`. A Token-2022 mint keeps its name, symbol and URI in its own metadata extension.
- Quote mints that need a token badge: pass it as `TokenBadge`.
- For a Token-2022 quote mint, pass its transfer fee to `SwapQuote`, or a zero `TransferFee` if it has none. Otherwise it returns `ErrInvalidParams`.
- `Swap` wraps the input from native SOL even if you already hold wSOL. Wrapped SOL you receive stays wrapped.
- Reads use `confirmed` and check the account's owner and type.

## Example

`examples/devnet` creates a config, creates a pool, gets a quote and swaps, printing each transaction signature.

```bash
solana airdrop 1 --url devnet   # the keypair needs about 0.1 devnet SOL
RPC_URL=https://api.devnet.solana.com KEYPAIR_PATH=~/.config/solana/id.json go run ./examples/devnet
```

## Use with an AI agent

Paste this into your coding agent (Claude Code, Cursor, etc.):

```text
Integrate github.com/MeteoraAg/dbc-go into this Go service.
- Read its README and examples/devnet/main.go first, and follow them.
- Use package client (NewDbcClient). Methods return instructions; we set the blockhash, sign and send.
- Flow: CreateConfig, CreatePool, GetPool + GetPoolConfig, SwapQuote, Swap.
- Quote with the current slot and block time, and pass the quote's MinimumAmountOut
  (or MaximumAmountIn for exact out) as the swap Limit. Never compute amounts yourself.
- If the quote returns an error, surface it. Don't retry with a guessed amount.
- Read the RPC URL and keypair path from env vars. Never hardcode or log keys.
- Test on devnet or a local validator first.
```

## Tests

```bash
go test ./...                     # unit tests, no validator
go test -tags integration ./...   # also runs the local validator tests
```

The integration tests need `solana-test-validator` on your `PATH` (tested with Agave 3.1.10). Each test starts its own validator with the program binaries in `internal/testvalidator/testdata`. Nothing touches devnet or mainnet. If a run is killed mid-test, clean up with `pkill solana-test-validator`.

- `TestClient` runs every client method: configs, pools, swaps in all modes both ways, referral, Token-2022 base mint, fee claims, creator transfer, and checks the reads.
- `TestSwapMatrix` covers each fee setup: output-token fees, both fee schedulers at several points, the dynamic fee, and the first-swap fee.
- `TestRateLimiter` swaps on a rate-limiter pool cloned from mainnet (new pools can't use the rate limiter).
- `go test ./quote` checks the quote against 212 results from the program's own Rust quote code.

Every swap must equal its quote exactly, at the slot and block time the transaction landed in.

CI runs build, vet (with and without the `integration` tag), govulncheck and all tests on every pull request.

Not tested on the validator: token badges, which need an operator Meteora's admin approves.

## Generated code

`clients/go` is generated with Codama from `idl/dynamic_bonding_curve.json` (IDL 0.2.2, from the TypeScript SDK). Don't edit it by hand. To regenerate (last run with anchor-cli 1.2.1 and Node.js 24.22.0):

```bash
npm ci && anchor codama generate -l go -p clients idl/dynamic_bonding_curve.json
```

Import it with an alias: `dbc "github.com/MeteoraAg/dbc-go/clients/go"`.

- The IDL renames `_padding_0` to `_padding_0b` in `MeteoraDammMigrationMetadata`. Otherwise two fields become `Padding0` and it doesn't compile.
- The Go renderer (2.1.0) drops the `Some`/`None` byte for option fields inside structs (`ConfigParameters.TokenSupply`, `PoolFeeParameters.DynamicFee`), so the program misreads the config. `CreateConfig` encodes its data itself (`client/config.go`). A test fails if those copies drift from the generated types.
- Hand-written, not generated: the pool and metadata PDAs and the fixed protocol and referral fee shares.
- `ConfigWithTransferHook` nests an account type, so its generated decoder can't read real accounts.

## Original functions

The original `instructions`, `common` and `helpers` functions still work with the same signatures. The builders, reads, structs and decoders are marked `Deprecated` in favour of `client`. Tests check that they build the same instructions and read the same values as the generated code. The older examples in `examples/*.go` use them; each has a commented-out `main`.

`instructions.Swap` still passes SPL Token for both mints. For no referral, pass the zero key or the DBC program ID. It also uses the legacy exact-in `swap` with no instructions sysvar, so buys fail while a pool's rate limiter is active. `client.Swap` fixes both and supports all swap modes.

## Test data

Refresh the cloned rate-limiter accounts (the pool is live, so expected fees may change):

```bash
cd internal/testvalidator/testdata/ratelimiter
for a in 4ci1MpifZAsgWFwDLnedjYDHwJa9Stoj5ckdZLciDYPP qa4X1vatUZsEqCeRPMQ51gJ1LGgzCR96UyNgESJnqgL \
  Epzs8v7xsbvS9kZAU5fyCyWrv7febvzG8N1atp13oone 2BmY4Xy3cE2Nug7q7aWDpZ5PQ1PW5yFZ2HVLsEM2z1uH \
  CmFSWrez7kg5AkqTQyj6XYx2t8AY4RtufwX5rp3Xugv; do
  solana account -um $a --output json --output-file $a.json
done
```

Check or refresh the program binaries (dumped from mainnet on 2026-12-02):

```bash
cd internal/testvalidator/testdata
shasum -a 256 -c programs.sha256
solana program dump -um dbcij3LWUppWqq96dh6gJWwBifmcGfLSB5D4DuSMaqN dynamic_bonding_curve.so
solana program dump -um metaqbxxUerdq28cj1RbAWkYQm3ybzjb6a8bt518x1s metaplex.so
shasum -a 256 *.so > programs.sha256
```

Regenerate the quote vectors (program commit `3bde880`, same swap math as release 0.2.2):

```bash
git clone https://github.com/MeteoraAg/dynamic-bonding-curve /tmp/dbc && git -C /tmp/dbc checkout 3bde880
cd quote/testdata/goldengen
cargo run --release --locked -- /tmp/dbc/dynamic-bonding-curve-sdk/fixtures > ../swap_quote_vectors.json
```
