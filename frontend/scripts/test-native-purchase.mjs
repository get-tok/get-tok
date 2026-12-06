import assert from 'node:assert/strict'
import { readFile, stat } from 'node:fs/promises'
import { isAbsolute } from 'node:path'
import { setTimeout } from 'node:timers/promises'
import { chromium } from 'playwright'

// test-native-purchase.mjs exercises the built GetTok subscription portal with
// a synthetic account and the actual payment host. Password login, purchase
// intention, checkout navigation and confirmation all use their rendered pages.
// The signed payment evidence must reach the native receipt owner before the
// portal may display an active purchased interval. No browser token is injected.
//
// The surrounding Go fixture supplies an owner-readable credential file and
// exact loopback origins. A disposable HTTPS checkout certificate is trusted
// only inside this isolated test context, whose network access is restricted to
// those two origins. Failure reports identify a phase and confirmation HTTP status
// without recording secret inputs, bodies, cookies, callbacks or browser traces.

// Test input and exact destinations belong to one disposable process tree.
// They cannot select a remote account, provider, or public payment endpoint.
const fixturePath = process.env.GETTOK_NATIVE_E2E_FIXTURE
assert.ok(isAbsolute(fixturePath ?? ''), 'An absolute fixture file is required')
assert.equal((await stat(fixturePath)).mode & 0o077, 0, 'Fixture file must be private')
const fixture = JSON.parse(await readFile(fixturePath, 'utf8'))
const origin = new URL(fixture.origin)
const checkout = new URL(fixture.checkoutOrigin)
assert.equal(origin.origin, fixture.origin)
assert.equal(origin.protocol, 'http:')
assert.equal(origin.hostname, '127.0.0.1')
assert.equal(checkout.origin, fixture.checkoutOrigin)
assert.equal(checkout.protocol, 'https:')
assert.equal(checkout.hostname, '127.0.0.1')
assert.ok(fixture.email.endsWith('@example.invalid'))
assert.ok(fixture.password.length >= 32)
assert.ok(!process.env.DEBUG && !process.env.PWDEBUG, 'Secret diagnostics must be disabled')

// The phase and bounded confirmation status are the only retained failure details.
// This process closes its browser on completion, error, or parent cancellation.
let phase = 'launch'
let confirmationStatus = null
let browser

// closeBrowser releases the owned browser after parent cancellation or completion.
// Concurrent cleanup uses Playwright's idempotent close and leaves no outstanding
// password form, popup, or confirmation task for a later fixture process.
async function closeBrowser() {
  await browser?.close()
}
process.once('SIGINT', closeBrowser)
process.once('SIGTERM', closeBrowser)

try {
  browser = await chromium.launch({
    headless: true,
    executablePath: process.env.GETTOK_NATIVE_E2E_BROWSER || undefined,
  })
  // The synthetic checkout owns a newly generated certificate. Trust is scoped
  // to this context, and exact-origin routing prevents navigation outside it.
  const context = await browser.newContext({ locale: 'en-US', ignoreHTTPSErrors: true })
  await context.route('**/*', async (route) => {
    const target = new URL(route.request().url())
    if (target.origin === origin.origin || target.origin === checkout.origin) {
      await route.continue()
    } else {
      await route.abort('blockedbyclient')
    }
  })
  const page = await context.newPage()
  phase = 'password-login'
  await page.goto(`${origin.origin}/login`, { waitUntil: 'domcontentloaded' })
  await page.locator('#email').fill(fixture.email)
  await page.locator('#password').fill(fixture.password)
  await page.locator('form button[type="submit"]').click()
  await page.waitForURL((url) => url.origin === origin.origin && url.pathname !== '/login')

  phase = 'native-purchase'
  await page.goto(`${origin.origin}/subscriptions`, { waitUntil: 'domcontentloaded' })
  const panel = page
    .getByRole('heading', { name: 'Agent Teams subscription', exact: true })
    .locator('..')
  await panel.getByRole('button', { name: 'Subscribe', exact: true }).first().click()
  const link = panel.getByRole('link', { name: 'Continue to secure payment', exact: true })
  await link.waitFor({ state: 'visible' })
  const checkoutUrl = new URL(await link.getAttribute('href'))
  assert.equal(checkoutUrl.origin, checkout.origin)
  // Observe the actual anchor-created page before clicking, preserving the
  // browser navigation boundary and preventing a fast popup from being missed.
  const [confirmation] = await Promise.all([context.waitForEvent('page'), link.click()])
  phase = 'signed-payment-confirmation'
  // Register the exact POST witness before submitting the real checkout form.
  // Joining both promises handles either failure without orphaning its deadline.
  const [confirmed] = await Promise.all([
    confirmation.waitForResponse(
      (response) =>
        response.url() === checkoutUrl.toString() &&
        response.request().method() === 'POST' &&
        response.request().isNavigationRequest(),
    ),
    confirmation.getByTestId('native-synthetic-confirm').click(),
  ])
  confirmationStatus = confirmed.status()
  assert.equal(confirmationStatus, 200, 'Synthetic payment evidence was not durably admitted')

  phase = 'native-fulfillment'
  const active = panel.getByText('Active', { exact: true })
  const deadline = Date.now() + 90_000
  // Evidence delivery runs independently of checkout. Explicit reads observe
  // committed state without asserting success from the provider's return URL.
  while (!(await active.isVisible()) && Date.now() < deadline) {
    await panel.getByRole('button', { name: 'Refresh status', exact: true }).click()
    await setTimeout(300)
  }
  assert.ok(await active.isVisible(), 'Native payment fulfillment did not become active')
  process.stdout.write(`${JSON.stringify({ nativePurchaseBrowser: 'passed' })}\n`)
} catch {
  process.stderr.write(
    `${JSON.stringify({ nativePurchaseBrowser: 'failed', phase, confirmationStatus })}\n`,
  )
  process.exitCode = 1
} finally {
  await closeBrowser()
}
