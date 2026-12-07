import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { createServer as httpsServer } from 'node:https'
import { createServer as httpServer } from 'node:http'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { chromium } from 'playwright'

// test-native-checkout-tls.mjs exercises the synthetic checkout's HTTPS popup
// and form submission with the installed Chromium browser. A checkout can fail
// before confirmation when the browser cannot negotiate its certificate
// algorithm; ignoring certificate trust errors does not establish transport
// compatibility. Each case presents the same confirmation button through two
// disposable loopback origins and the purchase browser's existing route fence.
//
// RSA requires a real form POST and its HTTP 200 response. Ed25519 records
// diagnostic behavior without making continued browser rejection a prerequisite.
// Both cases retain bounded transport codes and status observations. The full
// subscription journey remains responsible for payment evidence, native grants,
// actual Desktop execution and secure storage; this isolated probe supplies only
// the browser transport boundary evidence.

// main reports whether the installed browser completes the RSA confirmation.
// GETTOK_NATIVE_E2E_BROWSER must name an absolute browser executable, and OpenSSL
// must be available on PATH. Each algorithm uses its own browser context, two
// loopback listeners and freshly generated certificate directory.
//
// Popup and POST response waits begin before their triggering clicks, preventing
// fast navigation from completing before its observer exists. Confirmation
// requires the server's POST count and the matching browser response together.
// An unobserved form response remains null in the diagnostic result.
// Case cleanup precedes the next algorithm. Setup or cleanup errors reach the
// outer bounded reporter rather than exposing raw errors or reporting success.
async function main() {
  const execute = promisify(execFile)
  const executablePath = process.env.GETTOK_NATIVE_E2E_BROWSER
  if (!path.isAbsolute(executablePath ?? '')) throw new Error('Browser input is required')
  const browser = await chromium.launch({ headless: true, executablePath })
  const results = []
  try {
    for (const algorithm of ['ed25519', 'rsa:2048']) {
      const dir = await mkdtemp(path.join(tmpdir(), 'native-checkout-tls-'))
      let secure, plain, context
      try {
        // Bound certificate generation so a stuck fixture dependency cannot
        // consume the separate subscription journey's execution budget.
        await execute(
          'openssl',
          [
            'req',
            '-x509',
            '-newkey',
            algorithm,
            ...(algorithm === 'rsa:2048' ? ['-sha256'] : []),
            '-nodes',
            '-days',
            '1',
            '-subj',
            '/CN=localhost',
            '-addext',
            'subjectAltName=IP:127.0.0.1,DNS:localhost',
            '-keyout',
            path.join(dir, 'key.pem'),
            '-out',
            path.join(dir, 'cert.pem'),
          ],
          { timeout: 15000 },
        )
        const tlsErrors = [],
          requestErrors = []
        let posts = 0
        let responseStatus = null
        secure = httpsServer(
          {
            key: await readFile(path.join(dir, 'key.pem')),
            cert: await readFile(path.join(dir, 'cert.pem')),
          },
          (request, response) => {
            // Count the form submission before replying, so its browser
            // acknowledgement cannot arrive before the server-side POST witness.
            if (request.method === 'POST') posts++
            response.writeHead(200, {
              'content-type': 'text/html; charset=utf-8',
              'cache-control': 'no-store',
              'content-security-policy':
                "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
            })
            response.end(
              '<!doctype html><html><body><form method="post"><button type="submit" data-testid="native-synthetic-confirm">Confirm synthetic payment</button></form></body></html>',
            )
          },
        )
        // Bound incomplete HTTP requests before closing this case.
        secure.requestTimeout = 15000
        // Retain symbolic error identifiers only; descriptive error objects may
        // include details that do not belong in the bounded diagnostic output.
        secure.on('tlsClientError', (error) => {
          if (typeof error.code === 'string' && /^ERR_[A-Z0-9_]{1,96}$/u.test(error.code))
            tlsErrors.push(error.code)
        })
        await new Promise((resolve) => secure.listen(0, '127.0.0.1', resolve))
        const checkout = 'https://127.0.0.1:' + secure.address().port
        plain = httpServer((request, response) => {
          response.writeHead(200, { 'content-type': 'text/html' })
          response.end(
            '<a target="_blank" rel="noopener noreferrer" href="' +
              checkout +
              '/checkout/synthetic-probe">Continue</a>',
          )
        })
        await new Promise((resolve) => plain.listen(0, '127.0.0.1', resolve))
        const portal = 'http://127.0.0.1:' + plain.address().port
        // Trust the disposable certificate inside this context; the following
        // origin fence still refuses navigation and requests outside its owners.
        context = await browser.newContext({ locale: 'en-US', ignoreHTTPSErrors: true })
        await context.route('**/*', async (route) => {
          const origin = new URL(route.request().url()).origin
          if (origin === portal || origin === checkout) await route.continue()
          else await route.abort('blockedbyclient')
        })
        // Browser failures can contain complete URLs. Extract the transport code
        // alone so both algorithm cases expose the same bounded diagnostic shape.
        context.on('requestfailed', (request) => {
          const code = request.failure()?.errorText?.match(/net::ERR_[A-Z0-9_]+/u)?.[0]
          if (code) requestErrors.push(code)
        })
        const page = await context.newPage()
        await page.goto(portal, { waitUntil: 'domcontentloaded' })
        // Register the observer before clicking and own both promises together;
        // a fast popup or failed click must not leave an unhandled page wait.
        const [confirmation] = await Promise.all([
          context.waitForEvent('page'),
          page.getByRole('link', { name: 'Continue', exact: true }).click(),
        ])
        let confirmed = false
        try {
          // Observe the exact form response before clicking. Promise.all owns
          // both failures, including a legacy TLS failure with no POST response.
          // The finite wait budget lets that missing response finish this case.
          const [response] = await Promise.all([
            confirmation.waitForResponse(
              (candidate) =>
                candidate.url() === checkout + '/checkout/synthetic-probe' &&
                candidate.request().method() === 'POST' &&
                candidate.request().isNavigationRequest(),
              { timeout: 8000 },
            ),
            confirmation.getByTestId('native-synthetic-confirm').click({ timeout: 8000 }),
          ])
          responseStatus = response.status()
          confirmed = posts === 1 && responseStatus === 200
        } catch {
          // Expected legacy incompatibility is represented by bounded transport
          // observations. A failed RSA confirmation still fails the whole probe.
        }
        results.push({
          algorithm,
          chromium: browser.version(),
          ignoreHTTPSErrors: true,
          exactOriginRoute: true,
          confirmed,
          posts,
          responseStatus,
          tlsErrors: [...new Set(tlsErrors)],
          requestErrors: [...new Set(requestErrors)],
        })
      } finally {
        // Close the context before its listeners to finish pending browser
        // requests, then remove only the fresh certificate directory for this case.
        await context?.close()
        for (const server of [plain, secure])
          if (server) {
            server.closeAllConnections()
            await new Promise((resolve) => server.close(resolve))
          }
        await rm(dir, { recursive: true, force: true })
      }
    }
  } finally {
    // This process owns the browser even after a failed case. Close it before
    // publishing results so a cleanup failure cannot be mistaken for success.
    await browser.close()
  }
  console.log(
    JSON.stringify({
      nativeCheckoutTLSProbe: results.find((x) => x.algorithm === 'rsa:2048')?.confirmed
        ? 'passed'
        : 'failed',
      results,
    }),
  )
  if (!results.find((x) => x.algorithm === 'rsa:2048')?.confirmed) process.exitCode = 1
}

// Setup and cleanup errors may include browser details. Preserve a failing exit
// status with a fixed phase instead of forwarding their messages or stacks.
main().catch(() => {
  process.stderr.write(
    `${JSON.stringify({ nativeCheckoutTLSProbe: 'failed', phase: 'probe-setup-or-cleanup' })}\n`,
  )
  process.exitCode = 1
})
