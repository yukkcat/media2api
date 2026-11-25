import type { ReactNode } from 'react'
import * as Collapsible from '@radix-ui/react-collapsible'
import { ChevronDown } from 'lucide-react'
import './disclosure.css'

/** A single optional section with the same keyboard and motion behavior across pages. */
export function Disclosure({ title, children }: { title: string; children: ReactNode }) {
  return <Collapsible.Root className="m2-disclosure">
    <Collapsible.Trigger className="m2-disclosure-trigger">
      <span>{title}</span><ChevronDown size={15} aria-hidden="true" />
    </Collapsible.Trigger>
    <Collapsible.Content className="m2-disclosure-content">
      <div className="m2-disclosure-body">{children}</div>
    </Collapsible.Content>
  </Collapsible.Root>
}
