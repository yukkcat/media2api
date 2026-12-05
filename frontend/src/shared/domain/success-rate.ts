/**
 * Unified success-rate grading aligned with kl-api / New API:
 * - excellent: 100% (full emerald green)
 * - good:      >= 90% and < 100% (emerald green, 80% strength — still healthy/green)
 * - warning:   >= 70% and < 90% (amber warning)
 * - critical:  < 70% (red degraded)
 * - unknown:   no completed samples
 */
export type SuccessRateLevel = 'excellent' | 'good' | 'warning' | 'critical' | 'unknown'
export type BucketHealthState = 'empty' | 'success' | 'good' | 'mixed' | 'failure'
export type SuccessTone = 'empty' | 'good' | 'warning' | 'failure'

export const SUCCESS_RATE_GOOD_MIN = 90
export const SUCCESS_RATE_WARNING_MIN = 70

export function getSuccessRateLevel(rate: number | null | undefined): SuccessRateLevel {
  if (rate == null || !Number.isFinite(rate)) return 'unknown'
  if (rate >= 100) return 'excellent'
  if (rate >= SUCCESS_RATE_GOOD_MIN) return 'good'
  if (rate >= SUCCESS_RATE_WARNING_MIN) return 'warning'
  return 'critical'
}

export function getSuccessTone(rate: number | null | undefined): SuccessTone {
  const level = getSuccessRateLevel(rate)
  if (level === 'excellent' || level === 'good') return 'good'
  if (level === 'warning') return 'warning'
  if (level === 'critical') return 'failure'
  return 'empty'
}

export function classifyCountBucket(succeeded: number, failed: number): BucketHealthState {
  const total = succeeded + failed
  if (total <= 0) return 'empty'
  if (failed === 0) return 'success'
  const rate = (succeeded / total) * 100
  if (rate >= SUCCESS_RATE_GOOD_MIN) return 'good'
  if (rate >= SUCCESS_RATE_WARNING_MIN) return 'mixed'
  return 'failure'
}

export function classifyBigIntBucket(succeeded: bigint, failed: bigint): BucketHealthState {
  const total = succeeded + failed
  if (total <= 0n) return 'empty'
  if (failed === 0n) return 'success'
  if (succeeded * 100n >= total * BigInt(SUCCESS_RATE_GOOD_MIN)) return 'good'
  if (succeeded * 100n >= total * BigInt(SUCCESS_RATE_WARNING_MIN)) return 'mixed'
  return 'failure'
}

export function classifyBigIntHealth(succeeded: bigint, failed: bigint): 'healthy' | 'attention' | 'critical' | 'idle' {
  const total = succeeded + failed
  if (total <= 0n) return 'idle'
  if (succeeded * 100n < total * BigInt(SUCCESS_RATE_WARNING_MIN)) return 'critical'
  if (succeeded * 100n < total * BigInt(SUCCESS_RATE_GOOD_MIN)) return 'attention'
  return 'healthy'
}
