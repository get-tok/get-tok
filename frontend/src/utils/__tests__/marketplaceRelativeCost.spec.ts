import { describe, expect, it } from 'vitest'

import { buildMarketplaceRelativeCosts } from '../marketplaceRelativeCost'

import type { MarketplaceModel } from '@/api/marketplace.types'

// marketplaceRelativeCost.spec.ts checks the public standard text basket and
// its group-relative display thresholds. Fixtures distinguish missing prices,
// explicit zero prices and unsupported interval-dependent quotes without
// introducing provider cost data or reproducing the settlement calculation.

// model creates a public priced-token card with explicit per-test quote overrides.
function model(
  id: string,
  pricing: Partial<MarketplaceModel['pricing']>,
): Pick<MarketplaceModel, 'id' | 'pricing'> {
  return {
    id,
    pricing: {
      pricing_mode: 'token',
      price_status: 'priced',
      input_price_per_token: 1,
      output_price_per_token: 1,
      ...pricing,
    },
  } as Pick<MarketplaceModel, 'id' | 'pricing'>
}

describe('buildMarketplaceRelativeCosts', () => {
  // Models with different input/output proportions must use the same fixed basket.
  // Their comparison retains the lowest positive quote as one without substituting input-only prices.
  it('compares the standard 80/20 basket to the lowest paid token quote', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', { input_price_per_token: 1, output_price_per_token: 3 }),
      model('double', { input_price_per_token: 2, output_price_per_token: 6 }),
      model('different-mix', { input_price_per_token: 5, output_price_per_token: 1 }),
    ])

    expect(costs.get('baseline')).toEqual({ ratio: 1, fillPercent: 20, level: 'low' })
    expect(costs.get('double')).toEqual({ ratio: 2, fillPercent: 40, level: 'low' })
    expect(costs.get('different-mix')?.ratio).toBeCloseTo(3)
  })

  // Explicit zero text prices remain separate from absent or unsupported prices.
  // Cache prices do not participate, so a free level describes the base basket only.
  it('keeps explicit free prices distinct from missing prices', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('free', {
        input_price_per_token: 0,
        output_price_per_token: 0,
        cache_write_price_per_token: 5,
      }),
      model('paid', { input_price_per_token: 1, output_price_per_token: 1 }),
      model('unknown', { input_price_per_token: undefined }),
      model('image', { pricing_mode: 'image' }),
    ])

    expect(costs.get('free')?.level).toBe('free')
    expect(costs.get('paid')?.ratio).toBe(1)
    expect(costs.has('unknown')).toBe(false)
    expect(costs.has('image')).toBe(false)
  })

  // One comparable quote cannot support a within-group comparison against peers.
  // Missing or unpriced neighbors must not supply the second card or a fabricated zero.
  it('does not render an indicator when fewer than two models have comparable prices', () => {
    expect(buildMarketplaceRelativeCosts([model('only-one', {})]).size).toBe(0)
    expect(
      buildMarketplaceRelativeCosts([
        model('priced', {}),
        model('unpriced', { price_status: 'unpriced' }),
      ]).size,
    ).toBe(0)
  })

  // Ratios at both fixed boundaries retain their documented qualitative levels.
  // Larger ratios fill the bar while preserving the original ratio for the explanatory tooltip.
  it('caps the bar without capping the displayed relative ratio', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', {}),
      model('medium', { input_price_per_token: 3, output_price_per_token: 3 }),
      model('upper-medium', { input_price_per_token: 5, output_price_per_token: 5 }),
      model('expensive', { input_price_per_token: 10, output_price_per_token: 10 }),
    ])

    expect(costs.get('expensive')?.ratio).toBe(10)
    expect(costs.get('expensive')?.fillPercent).toBe(100)
    expect(costs.get('medium')?.level).toBe('medium')
    expect(costs.get('upper-medium')?.level).toBe('medium')
    expect(costs.get('expensive')?.level).toBe('high')
  })

  // Decimal token prices can place an exact boundary a few floating-point steps above it.
  // The labels absorb only that arithmetic error while the tooltip keeps the original ratio.
  it('keeps decimal quotes on inclusive boundaries without widening the cost bands', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', { input_price_per_token: 0.000001, output_price_per_token: 0.000001 }),
      model('exact-low', { input_price_per_token: 0.000002, output_price_per_token: 0.000002 }),
      model('above-low', {
        input_price_per_token: 0.000002001,
        output_price_per_token: 0.000002001,
      }),
      model('exact-medium', { input_price_per_token: 0.000005, output_price_per_token: 0.000005 }),
      model('above-medium', {
        input_price_per_token: 0.000005001,
        output_price_per_token: 0.000005001,
      }),
    ])

    expect(costs.get('exact-low')?.level).toBe('low')
    expect(costs.get('above-low')?.level).toBe('medium')
    expect(costs.get('exact-medium')?.level).toBe('medium')
    expect(costs.get('exact-medium')?.ratio).toBeGreaterThan(5)
    expect(costs.get('above-medium')?.level).toBe('high')
  })

  // A context price ladder has no single representative quote for the fixed basket.
  // Rejecting that card preserves both the peer baseline and the unknown display state.
  it('excludes context-dependent, negative and nonfinite quotes from the comparison', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', {}),
      model('peer', { input_price_per_token: 3, output_price_per_token: 3 }),
      model('interval', {
        input_price_per_token: 0,
        output_price_per_token: 0,
        context_intervals: [{ min_tokens: 0, max_tokens: 1000, input_price_per_token: 1 }],
      }),
      model('negative', { input_price_per_token: -1 }),
      model('infinite', { output_price_per_token: Infinity }),
      model('nan', { input_price_per_token: NaN }),
    ])
    expect([...costs.keys()]).toEqual(['baseline', 'peer'])
    expect(costs.get('peer')?.ratio).toBeCloseTo(3)
  })

  // An all-zero group has no paid reference model and no denominator to divide by.
  // Its explicit base prices still retain the free label without inventing a paid ratio.
  it('keeps an entirely free group finite without a paid baseline', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('free-a', { input_price_per_token: 0, output_price_per_token: 0 }),
      model('free-b', { input_price_per_token: 0, output_price_per_token: 0 }),
    ])
    expect([...costs.values()]).toEqual([
      { ratio: 0, fillPercent: 0, level: 'free' },
      { ratio: 0, fillPercent: 0, level: 'free' },
    ])
  })
})
