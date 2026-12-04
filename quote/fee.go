package quote

import (
	"math/big"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// Fixed by the program, not stored in PoolConfig (programs/dynamic-bonding-curve/src/constants.rs, mod fee).
const (
	feeDenominator     = 1_000_000_000
	maxFeeNumerator    = 990_000_000
	protocolFeePercent = 20     // share of the trading fee
	hostFeePercent     = 20     // referral share of the protocol fee
	basisPointMax      = 10_000 // constants.rs BASIS_POINT_MAX
)

// collectFeeMode values (state/virtual_pool.rs CollectFeeMode).
const (
	collectFeeQuoteToken  = 0
	collectFeeOutputToken = 1
)

type tradeDirection int

const (
	baseToQuote tradeDirection = iota
	quoteToBase
)

type feeMode struct {
	feesOnInput bool
	hasReferral bool
}

// getFeeMode ports state/fee.rs FeeMode::get_fee_mode. Only a buy in quote-token mode charges the input.
func getFeeMode(collectFeeMode uint8, dir tradeDirection, hasReferral bool) (feeMode, error) {
	switch collectFeeMode {
	case collectFeeQuoteToken:
		return feeMode{feesOnInput: dir == quoteToBase, hasReferral: hasReferral}, nil
	case collectFeeOutputToken:
		return feeMode{hasReferral: hasReferral}, nil
	}
	return feeMode{}, ErrInvalidPool
}

type feeSplit struct {
	trading, protocol, referral uint64
}

// splitFees ports config.rs PoolFeesConfig::split_fees: 20% to protocol, 20% of that to the referrer.
func splitFees(fee uint64, hasReferral bool) (feeSplit, error) {
	protocol, err := mulDivU64(fee, protocolFeePercent, 100, roundDown)
	if err != nil {
		return feeSplit{}, err
	}
	trading := fee - protocol
	var referral uint64
	if hasReferral {
		if referral, err = mulDivU64(protocol, hostFeePercent, 100, roundDown); err != nil {
			return feeSplit{}, err
		}
	}
	return feeSplit{trading: trading, protocol: protocol - referral, referral: referral}, nil
}

// excludedFeeAmount takes the fee out of an amount; the fee rounds up (config.rs get_excluded_fee_amount).
func excludedFeeAmount(numerator, included uint64) (excluded, fee uint64, err error) {
	if fee, err = mulDivU64(included, numerator, feeDenominator, roundUp); err != nil {
		return 0, 0, err
	}
	excluded, err = subU64(included, fee)
	return excluded, fee, err
}

// includedFeeAmount grosses an amount up by the fee, rounding up (config.rs get_included_fee_amount).
func includedFeeAmount(numerator, excluded uint64) (included, fee uint64, err error) {
	den, err := subU64(feeDenominator, numerator)
	if err != nil {
		return 0, 0, err
	}
	if included, err = mulDivU64(excluded, feeDenominator, den, roundUp); err != nil {
		return 0, 0, err
	}
	fee, err = subU64(included, excluded)
	return included, fee, err
}

// feeOnAmount ports config.rs get_fee_on_amount: the amount after fee, and the fee split.
func feeOnAmount(numerator, amount uint64, hasReferral bool) (uint64, feeSplit, error) {
	excluded, fee, err := excludedFeeAmount(numerator, amount)
	if err != nil {
		return 0, feeSplit{}, err
	}
	split, err := splitFees(fee, hasReferral)
	return excluded, split, err
}

// variableFeeNumerator ports config.rs DynamicFeeConfig::get_variable_fee_numerator:
// ceil((volatility_accumulator * bin_step)^2 * variable_fee_control / 1e11), in checked u128.
func variableFeeNumerator(d dbc.DynamicFeeConfig, v dbc.VolatilityTracker) (*big.Int, error) {
	if d.Initialized == 0 {
		return new(big.Int), nil
	}
	x, err := checkU128(new(big.Int).Mul(bigU128(v.VolatilityAccumulator), big.NewInt(int64(d.BinStep))))
	if err != nil {
		return nil, err
	}
	if x, err = checkU128(x.Mul(x, x)); err != nil {
		return nil, err
	}
	if x, err = checkU128(x.Mul(x, bigU64(uint64(d.VariableFeeControl)))); err != nil {
		return nil, err
	}
	if x, err = checkU128(x.Add(x, big.NewInt(99_999_999_999))); err != nil {
		return nil, err
	}
	return x.Quo(x, big.NewInt(100_000_000_000)), nil
}

// totalFeeNumerator adds the dynamic fee to the base fee and caps at 99% (config.rs get_total_fee_numerator).
func totalFeeNumerator(fees dbc.PoolFeesConfig, v dbc.VolatilityTracker, baseNumerator uint64) (uint64, error) {
	variable, err := variableFeeNumerator(fees.DynamicFee, v)
	if err != nil {
		return 0, err
	}
	total, err := checkU128(variable.Add(variable, bigU64(baseNumerator)))
	if err != nil {
		return 0, err
	}
	if total.Cmp(big.NewInt(maxFeeNumerator)) > 0 {
		return maxFeeNumerator, nil
	}
	return total.Uint64(), nil
}
