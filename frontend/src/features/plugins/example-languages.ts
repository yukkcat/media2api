import type { AdditionalExampleLanguage, ExampleLanguage, ExampleRequest } from './example-request'
import { renderNodeExample, renderPHPExample } from './example-node-php'
import { renderGoExample, renderJavaExample, renderCSharpExample } from './example-compiled'
import { renderCurlExample, renderPythonExample, type ResponseImages } from './example-shell-python'

export function buildExample(language: ExampleLanguage, request: ExampleRequest, responseImages?: ResponseImages): string {
  if (language === 'curl') return renderCurlExample(request)
  if (language === 'python') return renderPythonExample(request, responseImages)
  return buildAdditionalExample(language, request)
}

export function buildAdditionalExample(language: AdditionalExampleLanguage, request: ExampleRequest): string {
  if (request.body.kind === 'json') {
    request = { ...request, headers: { ...request.headers, 'Content-Type': 'application/json' } }
  }
  switch (language) {
    case 'javascript': return renderNodeExample(request, false)
    case 'typescript': return renderNodeExample(request, true)
    case 'go': return renderGoExample(request)
    case 'java': return renderJavaExample(request)
    case 'csharp': return renderCSharpExample(request)
    case 'php': return renderPHPExample(request)
  }
}
