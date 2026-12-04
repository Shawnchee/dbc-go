package client

import (
	"context"
	"fmt"

	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
	"github.com/MeteoraAg/dbc-go/helpers"
)

// tokenTypeSplToken is the config's token_type for an SPL Token base mint (state/config.rs TokenType).
const tokenTypeSplToken = 0

// CreatePoolParams is the input to CreatePool.
type CreatePoolParams struct {
	// Config is the pool config the pool trades on.
	Config solana.PublicKey
	// BaseMint is the address of a new keypair; the program creates the mint there, so it must sign.
	BaseMint solana.PublicKey
	// Creator becomes the pool creator and signs.
	Creator solana.PublicKey
	// Payer pays rent and any pool creation fee, and signs.
	Payer solana.PublicKey
	// Name, Symbol and URI go into the base mint's Metaplex metadata.
	Name   string
	Symbol string
	URI    string
	// TokenBadge is the quote mint's token badge, needed only when the mint is not
	// supported without one (utils/token.rs get_mint_score). Nil passes none.
	TokenBadge *solana.PublicKey
}

// CreatePool returns the instructions that create a pool with a new SPL Token base mint.
// It reads the config and the quote mint.
func (c *DbcClient) CreatePool(ctx context.Context, p CreatePoolParams) ([]solana.Instruction, error) {
	cfg, err := c.GetPoolConfig(ctx, p.Config)
	if err != nil {
		return nil, err
	}
	if cfg.TokenType != tokenTypeSplToken {
		return nil, fmt.Errorf("%w: config token type %d, only SPL Token base mints", ErrUnsupported, cfg.TokenType)
	}
	programs, err := c.tokenPrograms(ctx, cfg.QuoteMint)
	if err != nil {
		return nil, err
	}

	pool := helpers.DeriveDbcPoolPDA(cfg.QuoteMint, p.BaseMint, p.Config)
	b := dbc.NewInitializeVirtualPoolWithSplTokenInstructionBuilder().
		SetParams(dbc.InitializePoolParameters{Name: p.Name, Symbol: p.Symbol, Uri: p.URI}).
		SetConfigAccount(p.Config).
		SetPoolAuthorityAccount(poolAuthority).
		SetCreatorAccount(p.Creator).
		SetBaseMintAccount(p.BaseMint).
		SetQuoteMintAccount(cfg.QuoteMint).
		SetPoolAccount(pool).
		SetBaseVaultAccount(helpers.DeriveTokenVaultPDA(pool, p.BaseMint)).
		SetQuoteVaultAccount(helpers.DeriveTokenVaultPDA(pool, cfg.QuoteMint)).
		SetMintMetadataAccount(helpers.DeriveMintMetadataPDA(p.BaseMint)).
		SetMetadataProgramAccount(solana.MustPublicKeyFromBase58(common.MetadataProgram)).
		SetPayerAccount(p.Payer).
		SetTokenQuoteProgramAccount(programs[0]).
		SetTokenProgramAccount(solana.TokenProgramID).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID)
	if p.TokenBadge != nil {
		b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(*p.TokenBadge))
	}
	ix, err := b.ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build initialize_virtual_pool_with_spl_token: %w", err)
	}
	return []solana.Instruction{ix}, nil
}
