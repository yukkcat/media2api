import openapiTS, { astToString } from 'openapi-typescript'
import ts from 'typescript'
import { readFile, writeFile, mkdir } from 'node:fs/promises'

const input = new URL('../../docs/api/operator.yaml', import.meta.url)
const output = new URL('../src/shared/api/generated.ts', import.meta.url)
const ast = await openapiTS(input, {
  transform(schema) {
    if (schema.type === 'integer' && schema.format === 'int64') {
      return ts.factory.createUnionTypeNode([
        ts.factory.createKeywordTypeNode(ts.SyntaxKind.NumberKeyword),
        ts.factory.createKeywordTypeNode(ts.SyntaxKind.StringKeyword),
      ])
    }
  },
})
const generated = '// Generated from docs/api/operator.yaml. Run pnpm generate; do not edit.\n'
  + '// int64: safe values are numbers; larger integers are exact decimal strings.\n'
  + astToString(ast)
if (process.argv.includes('--check')) {
  if ((await readFile(output, 'utf8')).replaceAll('\r\n', '\n') !== generated.replaceAll('\r\n', '\n')) {
    throw new Error('Operator types are stale. Run pnpm generate.')
  }
  console.log('Operator generated types are current.')
} else {
  await mkdir(new URL('../src/shared/api/', import.meta.url), { recursive: true })
  await writeFile(output, generated)
}
