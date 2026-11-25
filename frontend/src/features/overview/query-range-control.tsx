import { CalendarDays, CalendarRange } from 'lucide-react'
import type { DateRange } from 'react-day-picker'
import { useEffect, useState } from 'react'
import { Button, Input } from '@/shared/components/primitives'
import { Select } from '@/shared/components/select'
import { Calendar } from '@/shared/components/ui/calendar'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from '@/shared/components/ui/dialog'
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover'
import {
  appliedRangeLabel,
  beijingDateTimeParts,
  customRangeWindow,
  isDateKey,
  isTimeValue,
  type AppliedRange,
  type RangePreset,
  resolveStatisticsWindow,
  rangeQueryKey,
} from './range'
import './query-range-control.css'

export type { AppliedRange, RangePreset }
export { resolveStatisticsWindow, rangeQueryKey }

type DraftRange = {
  fromDate: string
  toDate: string
  fromTime: string
  toTime: string
}

const presetOptions = [
  { value: '24h', label: '近 24 小时' },
  { value: '7d', label: '近 7 天' },
  { value: '30d', label: '近 30 天' },
  { value: 'custom', label: '自定义时间' },
] as const

function dateKeyToDate(value: string): Date | undefined {
  if (!isDateKey(value)) return undefined
  const [year, month, day] = value.split('-').map(Number)
  return new Date(year, month - 1, day, 12)
}

function dateFromCalendar(value: Date): string {
  return `${value.getFullYear()}-${String(value.getMonth() + 1).padStart(2, '0')}-${String(value.getDate()).padStart(2, '0')}`
}

function draftDateRange(draft: DraftRange): DateRange | undefined {
  const from = dateKeyToDate(draft.fromDate)
  if (!from) return undefined
  const to = dateKeyToDate(draft.toDate)
  return to ? { from, to } : { from }
}

function draftFromApplied(value: AppliedRange, now = new Date()): DraftRange {
  const window = value.preset === 'custom' ? value : resolveStatisticsWindow(value, now)
  const from = beijingDateTimeParts(window.from)
  const to = beijingDateTimeParts(window.to)
  return {
    fromDate: from.date,
    toDate: to.date,
    fromTime: from.time,
    toTime: to.time,
  }
}

function customWindow(draft: DraftRange) {
  if (!draft.fromDate || !draft.toDate) return null
  return customRangeWindow(draft.fromDate, draft.fromTime, draft.toDate, draft.toTime)
}

/** Keep the original compact range form; only the date input opens the shared calendar. */
export function QueryRangeControl({ value, onChange, description = '选择后会同时刷新概览卡片、图表和表现列表。48 小时以内按小时显示，更长范围按天显示。', layer = 'default' }: { value: AppliedRange; onChange: (value: AppliedRange) => void; description?: string; layer?: 'default' | 'above-sheet' }) {
  const [open, setOpen] = useState(false)
  const [preset, setPreset] = useState<RangePreset>(value.preset)
  const [draft, setDraft] = useState<DraftRange>(() => draftFromApplied(value))
  const [datePopoverOpen, setDatePopoverOpen] = useState(false)
  const [calendarSelectionStarted, setCalendarSelectionStarted] = useState(false)
  const [error, setError] = useState('')
  const [month, setMonth] = useState(() => dateKeyToDate(draft.fromDate) ?? new Date())

  useEffect(() => {
    if (!open) return
    setPreset(value.preset)
    const next = draftFromApplied(value)
    setDraft(next)
    setMonth(dateKeyToDate(next.fromDate) ?? new Date())
    setDatePopoverOpen(false)
    setCalendarSelectionStarted(false)
    setError('')
  }, [open, value])

  const selectedLabel = appliedRangeLabel(value)

  function handleDialogOpenChange(nextOpen: boolean) {
    setOpen(nextOpen)
    if (!nextOpen) setDatePopoverOpen(false)
  }

  function setDraftPart<K extends keyof DraftRange>(key: K, next: DraftRange[K]) {
    setDraft(previous => ({ ...previous, [key]: next }))
    setError('')
  }

  function choosePreset(next: RangePreset) {
    setPreset(next)
    setError('')
    if (next !== 'custom') return
    const nextDraft = draftFromApplied({ preset: '24h' })
    setDraft(nextDraft)
    setMonth(dateKeyToDate(nextDraft.fromDate) ?? new Date())
  }

  function selectCalendarRange(range: DateRange | undefined) {
    if (!range?.from) return
    if (!calendarSelectionStarted) {
      setCalendarSelectionStarted(true)
      setDraft(previous => ({
        ...previous,
        fromDate: dateFromCalendar(range.from!),
        toDate: '',
      }))
      setError('')
      return
    }
    setDraft(previous => ({
      ...previous,
      fromDate: dateFromCalendar(range.from!),
      toDate: range.to ? dateFromCalendar(range.to) : '',
    }))
    setError('')
    if (range.to) {
      setDatePopoverOpen(false)
      setCalendarSelectionStarted(false)
    }
  }

  function dateRangeLabel() {
    if (draft.fromDate && draft.toDate) return `${draft.fromDate} - ${draft.toDate}`
    if (draft.fromDate) return draft.fromDate
    return '选择日期范围'
  }

  function apply() {
    if (preset !== 'custom') {
      onChange({ preset })
      setOpen(false)
      return
    }
    if (!isDateKey(draft.fromDate) || !isDateKey(draft.toDate) || !isTimeValue(draft.fromTime) || !isTimeValue(draft.toTime)) {
      setError('请选择开始和结束日期，并填写有效的 24 小时时间。')
      return
    }
    const window = customWindow(draft)
    if (!window) {
      setError('结束时间须晚于开始时间，查询范围最多 31 天。')
      return
    }
    onChange({ preset: 'custom', ...window })
    setOpen(false)
  }

  return <Dialog open={open} onOpenChange={handleDialogOpenChange}>
    <DialogTrigger asChild>
      <Button variant="secondary" size="sm" aria-label={`查询时间，当前为${selectedLabel}`}>
        <CalendarRange size={14} aria-hidden="true" />查询
      </Button>
    </DialogTrigger>
    <DialogContent
      className={`m2-overview-query-range-dialog${layer === 'above-sheet' ? ' m2-dialog-above-sheet' : ''}`}
      overlayClassName={layer === 'above-sheet' ? 'm2-dialog-above-sheet' : undefined}
      onEscapeKeyDown={event => {
        if (!datePopoverOpen) return
        event.preventDefault()
        setDatePopoverOpen(false)
      }}
    >
      <DialogHeader>
        <DialogTitle>查询时间</DialogTitle>
        <DialogDescription>{description}实时并发始终显示当前快照。</DialogDescription>
      </DialogHeader>
      <form className="m2-overview-query-form" onSubmit={event => { event.preventDefault(); apply() }}>
        <div className="m2-overview-query-field">
          <label htmlFor="overview-range-preset">时间范围</label>
          <Select id="overview-range-preset" className="m2-overview-query-preset" aria-label="时间范围" value={preset} onValueChange={next => choosePreset(next as RangePreset)} options={[...presetOptions]} />
        </div>
        {preset === 'custom' && <>
          <div className="m2-overview-query-field">
            <label htmlFor="overview-range-date-trigger">日期范围</label>
            <Popover modal={false} open={datePopoverOpen} onOpenChange={next => {
              setDatePopoverOpen(next)
              setCalendarSelectionStarted(false)
              if (next) setMonth(dateKeyToDate(draft.fromDate) ?? new Date())
            }}>
              <PopoverTrigger asChild>
                <Button id="overview-range-date-trigger" type="button" variant="quiet" size="md" className="m2-overview-query-date-trigger" aria-label="选择日期范围" aria-expanded={datePopoverOpen}>
                  <CalendarDays size={14} aria-hidden="true" />
                  <span>{dateRangeLabel()}</span>
                </Button>
              </PopoverTrigger>
              <PopoverContent className="m2-overview-query-calendar-popover" side="bottom" align="start" sideOffset={8} collisionPadding={12} onOpenAutoFocus={event => event.preventDefault()}>
                <Calendar
                  mode="range"
                  selected={draftDateRange(draft)}
                  onSelect={selectCalendarRange}
                  numberOfMonths={1}
                  month={month}
                  onMonthChange={setMonth}
                  captionLayout="label"
                  startMonth={new Date(1970, 0)}
                  endMonth={new Date(new Date().getFullYear() + 1, 11)}
                  today={dateKeyToDate(beijingDateTimeParts(new Date()).date)}
                  aria-label="选择日期范围"
                  autoFocus
                />
              </PopoverContent>
            </Popover>
          </div>
          <div className="m2-overview-query-times">
            <div className="m2-overview-query-time-field">
              <label htmlFor="overview-range-from-time">开始时间</label>
              <Input id="overview-range-from-time" type="time" step={60} aria-label="开始时间" value={draft.fromTime} onChange={event => setDraftPart('fromTime', event.target.value)} />
            </div>
            <div className="m2-overview-query-time-field">
              <label htmlFor="overview-range-to-time">结束时间</label>
              <Input id="overview-range-to-time" type="time" step={60} aria-label="结束时间" value={draft.toTime} onChange={event => setDraftPart('toTime', event.target.value)} />
            </div>
          </div>
          <p className={`m2-overview-query-hint${error ? ' is-error' : ''}`} role={error ? 'alert' : undefined}>
            {error || '范围不超过 31 天；48 小时以内按小时显示，更长范围按天显示。'}
          </p>
        </>}
        <DialogFooter className="m2-overview-query-actions">
          <Button type="button" variant="quiet" size="sm" onClick={() => setOpen(false)}>取消</Button>
          <Button className="m2-overview-query-apply" variant="primary" size="sm" type="submit">应用查询</Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
}
