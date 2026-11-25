export type OutputSaveMode = 'ON_DEMAND' | 'MANAGED'

export const outputSaveOptions: { value: OutputSaveMode; label: string }[] = [
  { value: 'ON_DEMAND', label: '按需' },
  { value: 'MANAGED', label: '保存每张图片' },
]

export const maxOutputRetentionHours = 87600
export const validOutputRetention = (hours: number) =>
  Number.isInteger(hours) && hours >= 0 && hours <= maxOutputRetentionHours

export const onDemandHint = '同步请求的上下游格式一致时直接返回；需要转换或异步获取结果时保存图片。保存的图片统一按图片保留时间清理。'
