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
// GETTOK_NATIVE_E2E_STEP=upgrade runs the later step instead: after actual
// Desktop work has exhausted the paid allowance, it opens the upgrade link
// given in GETTOK_NATIVE_E2E_UPGRADE_URL without a session, signs in on the
// login page it is sent to, and requires the return to that link with the plan
// table, the marked current plan and the exhausted notice. It saves one
// screenshot of that page when a path is supplied.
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
const step = process.env.GETTOK_NATIVE_E2E_STEP || 'purchase'
assert.ok(['purchase', 'upgrade'].includes(step), 'Unknown browser step')
const screenshot = process.env.GETTOK_NATIVE_E2E_SCREENSHOT
assert.ok(!screenshot || isAbsolute(screenshot), 'Screenshot path must be absolute')
const upgradeUrl = step === 'upgrade' ? new URL(process.env.GETTOK_NATIVE_E2E_UPGRADE_URL) : null
assert.ok(
  !upgradeUrl || upgradeUrl.origin === origin.origin,
  'The upgrade link must stay on GetTok',
)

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

// purchase buys the first catalog offer through the real checkout page and
// waits until committed payment evidence shows the purchase as active.
async function purchase(context, page) {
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
}

// upgrade requires that sign-in returned to the upgrade link and that the page
// shows the plan table with the current plan and the exhausted notice.
async function upgrade(page) {
  phase = 'upgrade-page'
  const landed = new URL(page.url())
  assert.equal(landed.pathname + landed.search, upgradeUrl.pathname + upgradeUrl.search)
  const plans = page.getByTestId('native-plans')
  await plans.locator('tbody tr[aria-current="true"]').waitFor({ state: 'visible' })
  const notice = plans.getByRole('status')
  await notice.waitFor({ state: 'visible' })
  assert.match(await notice.textContent(), /has used its allowance for this period/)
  if (screenshot) await page.screenshot({ path: screenshot, fullPage: true })
}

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
  // The upgrade link needs a session, so the cabinet sends a fresh browser to
  // its login page and keeps the link as the place to return to.
  await page.goto(upgradeUrl ? upgradeUrl.href : `${origin.origin}/login`, {
    waitUntil: 'domcontentloaded',
  })
  await page.waitForURL((url) => url.origin === origin.origin && url.pathname === '/login')
  await page.locator('#email').fill(fixture.email)
  await page.locator('#password').fill(fixture.password)
  await page.locator('form button[type="submit"]').click()
  await page.waitForURL((url) => url.origin === origin.origin && url.pathname !== '/login')

  if (step === 'upgrade') {
    await upgrade(page)
    process.stdout.write(`${JSON.stringify({ nativeUpgradeBrowser: 'passed' })}\n`)
  } else {
    await purchase(context, page)
    process.stdout.write(`${JSON.stringify({ nativePurchaseBrowser: 'passed' })}\n`)
  }
} catch {
  const result = step === 'upgrade' ? 'nativeUpgradeBrowser' : 'nativePurchaseBrowser'
  process.stderr.write(`${JSON.stringify({ [result]: 'failed', phase, confirmationStatus })}\n`)
  process.exitCode = 1
} finally {
  await closeBrowser()
}
