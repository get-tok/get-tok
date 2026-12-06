/** generate.mjs invokes the pinned REST generator on the native owner's IDL.
 * It writes only a generated leaf; authored policy and package files stay outside
 * that directory. Checks select a separate temporary output before comparison.
 */
import { mkdir, writeFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import openapiTS, { astToString } from 'openapi-typescript'
const output = resolve(process.argv[2] ?? 'src/generated')
const ast = await openapiTS(new URL('../openapi.json', import.meta.url), { alphabetize: true })
await mkdir(output, { recursive: true })
await writeFile(resolve(output, 'api.ts'), astToString(ast))
