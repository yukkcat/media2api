import { ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react'
import type { ChangeEvent } from 'react'
import { DayPicker, type DateRange, type DayPickerProps, type DropdownProps } from 'react-day-picker'
import { zhCN } from 'date-fns/locale'
import { cn } from './utils'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './select'
import './calendar.css'

export type CalendarProps = DayPickerProps

function CalendarDropdown({ options, value, onChange, disabled, 'aria-label': ariaLabel }: DropdownProps) {
  return <Select value={String(value)} disabled={disabled} onValueChange={next => onChange?.({ target: { value: next } } as ChangeEvent<HTMLSelectElement>)}>
    <SelectTrigger className="m2-calendar-month-select" aria-label={ariaLabel}><SelectValue /></SelectTrigger>
    <SelectContent>{options?.map(option => <SelectItem key={option.value} value={String(option.value)} disabled={option.disabled}>{option.label}</SelectItem>)}</SelectContent>
  </Select>
}

/**
 * Calendar is a thin shared wrapper around react-day-picker. The feature owns
 * date/range semantics; this component owns only the project tokens, density,
 * and accessible Chinese navigation labels (Refactoring UI §3.2/§2.8).
 */
export function Calendar({ className, classNames, labels, components, ...props }: CalendarProps) {
  return <DayPicker
    {...props}
    locale={zhCN}
    showOutsideDays
    className={cn('m2-calendar', className)}
    labels={{
      labelNext: () => '下个月',
      labelPrevious: () => '上个月',
      labelMonthDropdown: () => '选择月份',
      labelYearDropdown: () => '选择年份',
      labelDayButton: (date, modifiers) => `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}${modifiers.selected ? '，已选择' : ''}`,
      ...labels,
    }}
    components={{
      Chevron: ({ orientation }) => orientation === 'left' ? <ChevronLeft className="size-4" aria-hidden="true" /> : orientation === 'right' ? <ChevronRight className="size-4" aria-hidden="true" /> : <ChevronDown className="size-4" aria-hidden="true" />,
      Dropdown: CalendarDropdown,
      ...components,
    }}
    classNames={{
      months: 'm2-calendar-months', month: 'm2-calendar-month',
      month_caption: 'm2-calendar-caption', caption_label: 'm2-calendar-caption-label',
      nav: 'm2-calendar-nav', button_previous: 'm2-calendar-nav-button m2-calendar-nav-previous', button_next: 'm2-calendar-nav-button m2-calendar-nav-next',
      month_grid: 'm2-calendar-grid', weekdays: 'm2-calendar-weekdays', weekday: 'm2-calendar-weekday',
      week: 'm2-calendar-week', day: 'm2-calendar-day', day_button: 'm2-calendar-day-button',
      dropdowns: 'm2-calendar-dropdowns', selected: 'm2-calendar-selected', range_start: 'm2-calendar-range-start', range_end: 'm2-calendar-range-end', range_middle: 'm2-calendar-range-middle', outside: 'm2-calendar-outside', disabled: 'm2-calendar-disabled', today: 'm2-calendar-today',
      ...classNames,
    }}
  />
}

export type { DateRange }

