// A single HTTP contract feeds every language renderer. Files are loaded by
// the generated program; no local image bytes or credentials enter the UI.
export type ExampleRequest = {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS'
  endpoint: string
  headers: Record<string, string>
  body: { kind: 'none' } | {
    kind: 'json'
    payload: Record<string, unknown>
    inlineImages?: { file: string; path: (string | number)[] }[]
  } | {
    kind: 'multipart'
    fields: Record<string, string | number>
    files: { field: string; file: string; mimeType: string }[]
  }
}

export const exampleLanguages = [
  { value: 'curl', label: 'cURL' },
  { value: 'python', label: 'Python' },
  { value: 'javascript', label: 'JavaScript' },
  { value: 'typescript', label: 'TypeScript' },
  { value: 'go', label: 'Go' },
  { value: 'java', label: 'Java' },
  { value: 'csharp', label: 'C#' },
  { value: 'php', label: 'PHP' },
] as const

export type ExampleLanguage = (typeof exampleLanguages)[number]['value']
export type AdditionalExampleLanguage = Exclude<ExampleLanguage, 'curl' | 'python'>

export const additionalLanguageNotes: Record<AdditionalExampleLanguage, string> = {
  javascript: 'Node.js 20+ · 保存为 example.mjs，运行 node example.mjs；输出响应 JSON。',
  typescript: 'Node.js 20+ · 保存为 example.ts，运行 npx tsx example.ts；输出响应 JSON。',
  go: 'Go 1.21+ · 保存为 main.go，运行 go run main.go；输出响应 JSON。',
  java: 'Java 17+ · 保存为 Main.java，运行 java Main.java；输出响应 JSON。',
  csharp: '.NET 8+ · 替换控制台项目的 Program.cs，运行 dotnet run；输出响应 JSON。',
  php: 'PHP 8.1+ · 启用 cURL 扩展，保存为 example.php，运行 php example.php。',
}
