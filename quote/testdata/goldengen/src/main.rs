// Prints swap-quote golden vectors computed by the DBC program crate.
// Usage: goldengen <program repo>/dynamic-bonding-curve-sdk/fixtures > ../swap_quote_vectors.json
use dynamic_bonding_curve::state::{PoolConfig, VirtualPool};
use dynamic_bonding_curve_sdk::{
    quote_exact_in::quote_exact_in, quote_exact_out::quote_exact_out,
    quote_partial_fill::quote_partial_fill,
};
use serde_json::{json, Value};

struct Fixture {
    config_disc: Vec<u8>,
    pool_disc: Vec<u8>,
    config: PoolConfig,
    pool: VirtualPool,
}

fn load(dir: &str, name: &str) -> Fixture {
    let c = std::fs::read(format!("{dir}/{name}_config.bin")).unwrap();
    let p = std::fs::read(format!("{dir}/{name}_pool.bin")).unwrap();
    Fixture {
        config_disc: c[..8].to_vec(),
        pool_disc: p[..8].to_vec(),
        config: bytemuck::pod_read_unaligned(&c[8..]),
        pool: bytemuck::pod_read_unaligned(&p[8..]),
    }
}

fn hex(b: &[u8]) -> String {
    b.iter().map(|x| format!("{x:02x}")).collect()
}

#[derive(Clone, Copy)]
enum Mode {
    ExactIn = 0,
    PartialFill = 1,
    ExactOut = 2,
}

struct Case {
    name: String,
    mode: Mode,
    base_for_quote: bool,
    amount: u64,
    referral: bool,
    first_swap: bool,
    offset: u64,
}

fn case(name: &str, mode: Mode, sell: bool, amount: u64, referral: bool, offset: u64) -> Case {
    Case { name: name.into(), mode, base_for_quote: sell, amount, referral, first_swap: false, offset }
}

fn run(f: &Fixture, c: &Case) -> Value {
    let point = f.pool.activation_point + c.offset;
    // Both clocks get the same point; the config's activation type picks one.
    let (ts, slot) = (point, point);
    // The program's eligibility rule (process_swap.rs); the SDK functions take the flag as given.
    let eligible = c.first_swap && f.config.is_first_swap_with_min_fee_enabled() && f.pool.is_first_swap() && !c.referral;
    let args = (&f.pool.pool_state, &f.config, c.base_for_quote, ts, slot, 0u64, None, None, c.amount, c.referral, eligible);
    let r = match c.mode {
        Mode::ExactIn => quote_exact_in(args.0, args.1, args.2, args.3, args.4, args.5, args.6, args.7, args.8, args.9, args.10),
        Mode::PartialFill => quote_partial_fill(args.0, args.1, args.2, args.3, args.4, args.5, args.6, args.7, args.8, args.9, args.10),
        Mode::ExactOut => quote_exact_out(args.0, args.1, args.2, args.3, args.4, args.5, args.6, args.7, args.8, args.9, args.10),
    };
    let mut v = json!({
        "name": c.name, "swap_mode": c.mode as u8, "swap_base_for_quote": c.base_for_quote,
        "amount": c.amount, "has_referral": c.referral, "first_swap": c.first_swap,
        "current_slot": slot, "current_timestamp": ts,
    });
    match r {
        Ok(r) => {
            let s = r.swap_result;
            v["expected"] = json!({
                "included_fee_input_amount": s.included_fee_input_amount,
                "excluded_fee_input_amount": s.excluded_fee_input_amount,
                "amount_left": s.amount_left,
                "output_amount": s.output_amount,
                "next_sqrt_price": s.next_sqrt_price.to_string(),
                "trading_fee": s.trading_fee,
                "protocol_fee": s.protocol_fee,
                "referral_fee": s.referral_fee,
            });
        }
        Err(e) => v["error"] = json!(error_name(&e.to_string())),
    }
    v
}

fn error_name(msg: &str) -> String {
    if let Some(i) = msg.find("error_name: \"") {
        let rest = &msg[i + 13..];
        return rest[..rest.find('"').unwrap()].to_string();
    }
    match msg {
        "amount is zero" => "AmountIsZero".into(),
        "virtual pool is completed" => "PoolIsCompleted".into(),
        "exceeded input amount" => "ExceededInputAmount".into(),
        _ => panic!("unmapped error: {msg}"),
    }
}

fn scenario(name: &str, f: &Fixture, cases: &[Case]) -> Value {
    let mut cfg = f.config_disc.clone();
    cfg.extend_from_slice(bytemuck::bytes_of(&f.config));
    let mut pool = f.pool_disc.clone();
    pool.extend_from_slice(bytemuck::bytes_of(&f.pool));
    json!({
        "name": name,
        "config": hex(&cfg),
        "pool": hex(&pool),
        "cases": cases.iter().map(|c| run(f, c)).collect::<Vec<_>>(),
    })
}

// Every mode, both directions, with and without referral, plus amounts that hit the curve ends.
fn standard_cases(buy: u64, sell: u64, buy_out: u64, sell_out: u64, offset: u64) -> Vec<Case> {
    use Mode::*;
    let mut v = vec![];
    for referral in [false, true] {
        let r = if referral { "_referral" } else { "" };
        v.push(case(&format!("exact_in_buy{r}"), ExactIn, false, buy, referral, offset));
        v.push(case(&format!("exact_in_sell{r}"), ExactIn, true, sell, referral, offset));
        v.push(case(&format!("partial_fill_buy{r}"), PartialFill, false, buy, referral, offset));
        v.push(case(&format!("partial_fill_sell{r}"), PartialFill, true, sell, referral, offset));
        v.push(case(&format!("exact_out_buy{r}"), ExactOut, false, buy_out, referral, offset));
        v.push(case(&format!("exact_out_sell{r}"), ExactOut, true, sell_out, referral, offset));
    }
    v.push(case("exact_in_buy_one_unit", ExactIn, false, 1, false, offset));
    v.push(case("exact_in_buy_zero", ExactIn, false, 0, false, offset));
    // Past the migration price: exact in and exact out fail, partial fill stops at the threshold.
    v.push(case("exact_in_buy_past_threshold", ExactIn, false, 1_000_000_000_000, false, offset));
    v.push(case("partial_fill_buy_past_threshold", PartialFill, false, 1_000_000_000_000, false, offset));
    v.push(case("partial_fill_buy_past_threshold_referral", PartialFill, false, 1_000_000_000_000, true, offset));
    v.push(case("exact_out_buy_past_threshold", ExactOut, false, 700_000_000_000_000, false, offset));
    // Below the start price: selling more base than the curve can absorb.
    v.push(case("exact_in_sell_past_start", ExactIn, true, 5_000_000_000_000_000, false, offset));
    v.push(case("partial_fill_sell_past_start", PartialFill, true, 5_000_000_000_000_000, false, offset));
    v.push(case("exact_out_sell_more_than_reserve", ExactOut, true, 1_000_000_000_000, false, offset));
    v
}

fn schedule_cases(offsets: &[u64]) -> Vec<Case> {
    use Mode::*;
    let mut v = vec![];
    for &o in offsets {
        v.push(case(&format!("exact_in_buy_at_{o}"), ExactIn, false, 1_000_000_000, false, o));
        v.push(case(&format!("exact_in_sell_at_{o}"), ExactIn, true, 500_000_000_000, false, o));
        v.push(case(&format!("exact_out_buy_at_{o}"), ExactOut, false, 100_000_000_000, false, o));
        v.push(case(&format!("partial_fill_buy_at_{o}"), PartialFill, false, 1_000_000_000_000, true, o));
    }
    v
}

fn main() {
    let dir = std::env::args().nth(1).expect("fixtures dir");
    let quote = load(&dir, "fee_in_quote");
    let both = load(&dir, "fee_in_both");
    let mut out = vec![];

    out.push(scenario("quote_fee_flat", &quote, &standard_cases(1_000_000_000, 500_000_000_000, 100_000_000_000, 500_000_000, 1000)));
    out.push(scenario("output_fee_flat", &both, &standard_cases(1_000_000_000, 500_000_000_000, 100_000_000_000, 500_000_000, 1000)));

    // Linear scheduler: 50% falling 4% per 60-point period for 10 periods.
    let mut lin = load(&dir, "fee_in_quote");
    lin.config.pool_fees.base_fee.cliff_fee_numerator = 500_000_000;
    lin.config.pool_fees.base_fee.first_factor = 10;
    lin.config.pool_fees.base_fee.second_factor = 60;
    lin.config.pool_fees.base_fee.third_factor = 40_000_000;
    lin.config.pool_fees.base_fee.base_fee_mode = 0;
    let offsets = [0, 59, 60, 125, 600, 100_000];
    out.push(scenario("quote_fee_linear_scheduler", &lin, &schedule_cases(&offsets)));

    // Exponential scheduler: 50% falling 10% per period, fees in the output token.
    let mut exp = load(&dir, "fee_in_both");
    exp.config.pool_fees.base_fee.cliff_fee_numerator = 500_000_000;
    exp.config.pool_fees.base_fee.first_factor = 10;
    exp.config.pool_fees.base_fee.second_factor = 60;
    exp.config.pool_fees.base_fee.third_factor = 1000;
    exp.config.pool_fees.base_fee.base_fee_mode = 1;
    out.push(scenario("output_fee_exponential_scheduler", &exp, &schedule_cases(&offsets)));

    // Rate limiter: 1% up to 1 SOL, +0.1% per further 1 SOL, for 100_000 slots.
    let mut rl = load(&dir, "fee_in_quote");
    rl.config.pool_fees.base_fee.cliff_fee_numerator = 10_000_000;
    rl.config.pool_fees.base_fee.first_factor = 10;
    rl.config.pool_fees.base_fee.second_factor = 100_000;
    rl.config.pool_fees.base_fee.third_factor = 1_000_000_000;
    rl.config.pool_fees.base_fee.base_fee_mode = 2;
    {
        use Mode::*;
        let mut v = vec![];
        for (o, tag) in [(0u64, "start"), (100_000, "last_point"), (100_001, "expired")] {
            v.push(case(&format!("exact_in_buy_below_reference_{tag}"), ExactIn, false, 500_000_000, false, o));
            v.push(case(&format!("exact_in_buy_at_reference_{tag}"), ExactIn, false, 1_000_000_000, false, o));
            v.push(case(&format!("exact_in_buy_above_reference_{tag}"), ExactIn, false, 3_500_000_000, false, o));
            v.push(case(&format!("exact_in_buy_far_above_reference_{tag}"), ExactIn, false, 50_000_000_000, true, o));
            v.push(case(&format!("exact_in_sell_{tag}"), ExactIn, true, 500_000_000_000, false, o));
            v.push(case(&format!("exact_out_buy_small_{tag}"), ExactOut, false, 10_000_000_000, false, o));
            v.push(case(&format!("exact_out_buy_large_{tag}"), ExactOut, false, 200_000_000_000, false, o));
            v.push(case(&format!("exact_out_sell_{tag}"), ExactOut, true, 500_000_000, false, o));
            v.push(case(&format!("partial_fill_buy_{tag}"), PartialFill, false, 3_500_000_000, false, o));
            v.push(case(&format!("partial_fill_buy_past_threshold_{tag}"), PartialFill, false, 1_000_000_000_000, false, o));
        }
        out.push(scenario("quote_fee_rate_limiter", &rl, &v));
    }

    // Dynamic fee on top of the flat fee, from a non-zero volatility accumulator.
    let mut dynf = load(&dir, "fee_in_quote");
    let d = &mut dynf.config.pool_fees.dynamic_fee;
    d.initialized = 1;
    d.max_volatility_accumulator = 14_460_000;
    d.variable_fee_control = 10_000;
    d.bin_step = 1;
    d.bin_step_u128 = 1_844_674_407_370_955;
    d.filter_period = 10;
    d.decay_period = 120;
    d.reduction_factor = 5000;
    // Not a round number, so the dynamic fee's ceiling division matters.
    dynf.pool.volatility_tracker.volatility_accumulator = 4_999_999;
    out.push(scenario("quote_fee_dynamic", &dynf, &standard_cases(1_000_000_000, 500_000_000_000, 100_000_000_000, 500_000_000, 1000)));

    // Dynamic fee pushing the total past the 99% cap.
    let mut cap = load(&dir, "fee_in_both");
    cap.config.pool_fees.base_fee.cliff_fee_numerator = 980_000_000;
    cap.config.pool_fees.dynamic_fee = dynf.config.pool_fees.dynamic_fee;
    cap.pool.volatility_tracker.volatility_accumulator = 14_460_000;
    out.push(scenario("output_fee_dynamic_capped", &cap, &schedule_cases(&[1000])));

    // First swap at the scheduler's minimum fee.
    let mut first = load(&dir, "fee_in_quote");
    first.config.pool_fees.base_fee = lin.config.pool_fees.base_fee;
    first.config.enable_first_swap_with_min_fee = 1;
    first.pool.has_swap = 0;
    {
        use Mode::*;
        let mut v = vec![];
        for (eligible, referral, tag) in [(true, false, "eligible"), (false, false, "not_claimed"), (true, true, "with_referral")] {
            for (mode, m) in [(ExactIn, "exact_in"), (PartialFill, "partial_fill")] {
                let mut c = case(&format!("{m}_buy_{tag}"), mode, false, 1_000_000_000, referral, 0);
                c.first_swap = eligible;
                v.push(c);
            }
            let mut c = case(&format!("exact_out_buy_{tag}"), ExactOut, false, 100_000_000_000, referral, 0);
            c.first_swap = eligible;
            v.push(c);
            let mut c = case(&format!("exact_in_sell_{tag}"), ExactIn, true, 500_000_000_000, referral, 0);
            c.first_swap = eligible;
            v.push(c);
        }
        out.push(scenario("quote_fee_first_swap_min_fee", &first, &v));
    }
    // Same config after the pool has had a swap: the discount no longer applies.
    let mut swapped = load(&dir, "fee_in_quote");
    swapped.config = first.config;
    swapped.pool.has_swap = 1;
    {
        let mut c = case("exact_in_buy_eligible_but_has_swap", Mode::ExactIn, false, 1_000_000_000, false, 0);
        c.first_swap = true;
        out.push(scenario("quote_fee_first_swap_used", &swapped, &[c]));
    }

    // Five-segment curve with the price in the second segment, so swaps cross curve points.
    let mut multi = load(&dir, "fee_in_quote");
    {
        let c = &mut multi.config;
        let (start, end, liq) = (c.sqrt_start_price, c.migration_sqrt_price, c.curve[0].liquidity);
        let tail = c.curve[1];
        for i in 0..4 {
            c.curve[i].sqrt_price = start + (end - start) * (i as u128 + 1) / 4;
            c.curve[i].liquidity = liq / 4 * (i as u128 + 2);
        }
        c.curve[4] = tail;
        multi.pool.sqrt_price = (c.curve[0].sqrt_price + c.curve[1].sqrt_price) / 2;
    }
    {
        use Mode::*;
        let mut v = standard_cases(1_000_000_000, 500_000_000_000, 100_000_000_000, 500_000_000, 1000);
        v.push(case("exact_in_buy_crosses_points", ExactIn, false, 40_000_000_000, false, 1000));
        v.push(case("exact_out_buy_crosses_points", ExactOut, false, 300_000_000_000_000, false, 1000));
        v.push(case("exact_in_sell_crosses_point", ExactIn, true, 100_000_000_000_000, true, 1000));
        v.push(case("exact_out_sell_crosses_point", ExactOut, true, 3_000_000_000, false, 1000));
        v.push(case("partial_fill_sell_crosses_point", PartialFill, true, 100_000_000_000_000, false, 1000));
        out.push(scenario("quote_fee_multi_segment_curve", &multi, &v));
    }

    // Rate limiter that reaches its 99% cap after 9 slices, so large trades pass max index.
    let mut rlcap = load(&dir, "fee_in_quote");
    rlcap.config.pool_fees.base_fee = rl.config.pool_fees.base_fee;
    rlcap.config.pool_fees.base_fee.first_factor = 1000;
    rlcap.config.enable_first_swap_with_min_fee = 1;
    rlcap.pool.has_swap = 0;
    {
        use Mode::*;
        let mut v = vec![];
        for amount in [9_000_000_000u64, 10_000_000_000, 10_000_000_001, 25_000_000_000] {
            v.push(case(&format!("exact_in_buy_{amount}"), ExactIn, false, amount, false, 0));
        }
        for amount in [1_000_000_000_000u64, 2_000_000_000_000, 4_000_000_000_000, 6_000_000_000_000] {
            v.push(case(&format!("exact_out_buy_{amount}"), ExactOut, false, amount, false, 0));
            v.push(case(&format!("exact_out_buy_{amount}_referral"), ExactOut, false, amount, true, 0));
        }
        v.push(case("partial_fill_buy_past_threshold", PartialFill, false, 1_000_000_000_000, false, 0));
        let mut c = case("exact_in_buy_first_swap_min_fee", ExactIn, false, 25_000_000_000, false, 0);
        c.first_swap = true;
        v.push(c);
        out.push(scenario("quote_fee_rate_limiter_capped", &rlcap, &v));
    }

    // Exponential scheduler with zero reduction: the fee stays at the cliff.
    let mut flatexp = load(&dir, "fee_in_both");
    flatexp.config.pool_fees.base_fee = exp.config.pool_fees.base_fee;
    flatexp.config.pool_fees.base_fee.third_factor = 0;
    out.push(scenario("output_fee_exponential_zero_reduction", &flatexp, &schedule_cases(&[0, 60, 600])));

    // Pool already at the migration threshold.
    let mut done = load(&dir, "fee_in_quote");
    done.pool.quote_reserve = done.config.migration_quote_threshold;
    out.push(scenario("quote_fee_curve_complete", &done, &[
        case("exact_in_buy", Mode::ExactIn, false, 1_000_000_000, false, 1000),
        case("exact_in_sell", Mode::ExactIn, true, 500_000_000_000, false, 1000),
    ]));

    let doc = json!({
        "generator": "goldengen: dynamic-bonding-curve-sdk quote functions at program commit 3bde880 (swap math identical to release 0.2.2)",
        "fixtures": "dynamic-bonding-curve-sdk/fixtures fee_in_quote_* and fee_in_both_* (mainnet accounts)",
        "scenarios": out,
    });
    println!("{}", serde_json::to_string_pretty(&doc).unwrap());
}
