import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { OperatorSessionProvider } from './app/session'
import { App } from './app/app'
import './styles/tokens.css'
import './styles/tailwind-ui.css'
import './styles/console.css'
import './styles/visual-system.css'
import './styles/page-layout.css'
import './shared/components/resource-directory-viewport.css'
import './styles/fonts.css'

const queryClient = new QueryClient({ defaultOptions: {
  queries: {
    retry: false,
    refetchOnWindowFocus: false,
    // Never spend polling traffic on a background tab. Individual live
    // queries use the shared visibility-aware interval policy.
    refetchIntervalInBackground: false,
    staleTime: 30_000,
  },
  mutations: { retry: false },
} })

ReactDOM.createRoot(document.getElementById('root')!).render(<React.StrictMode><QueryClientProvider client={queryClient}><OperatorSessionProvider><BrowserRouter><App /></BrowserRouter></OperatorSessionProvider></QueryClientProvider></React.StrictMode>)
