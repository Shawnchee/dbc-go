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
- The IDL is one release behind the program source, so instructions added since then have no generated builder.
