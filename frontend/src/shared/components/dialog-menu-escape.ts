import { createContext } from 'react'

export type RegisterDialogMenuEscape = (closeMenu: () => void) => () => void

/** Allows a dialog to consume Escape by closing its open, portalled menu first. */
export const DialogMenuEscapeContext = createContext<RegisterDialogMenuEscape | null>(null)
