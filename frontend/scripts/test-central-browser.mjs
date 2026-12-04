import assert from 'node:assert/strict'
import { mkdir, mkdtemp, readFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { isAbsolute, join } from 'node:path'
import { chromium, request } from 'playwright'

// test-central-browser.mjs qualifies the built GetTok authentication interface against
// the real loopback BFF, Keycloak, Identity service, and PostgreSQL fixture. The browser
// obtains its own cookie through the rendered sign-in flow; provider responses and
// browser authentication endpoints are exercised without mocks or injected cookies.
//
// The surrounding Go fixture creates the product account before browser login and
// later exercises central suspension with its separate session. This runner verifies
// the frontend callback, memory-only authentication, restoration after reload, CSRF
// rejection, and confirmed logout. An isolated request context replays the captured
// cookie and matching proof to distinguish server revocation from browser cookie deletion.
// Callback replay retains its original request only in closure memory. An owned
// Go-fixture proxy interruption checks network failure and recovery while the
// real authority stays running and the original cookie deadline remains fixed.
// Reports contain bounded outcomes and browser versions, never authorization codes,
// cookie values, CSRF proofs, passwords, or provider tokens.

// required reads one explicit native prerequisite without including its value in errors.
function required(name) {
  const value = process.env[name]
  assert.ok(typeof value === 'string' && value.length > 0, `Native browser requires ${name}`)
  return value
}

// Native browser inputs are restricted to the disposable fixture's exact origins.
// Production credentials and arbitrary redirect destinations are outside this runner's scope.
const origin = required('GETTOK_NATIVE_ORIGIN') // Real GetTok fixture origin.
const issuer = required('IDENTITY_TEST_ISSUER') // Real Keycloak fixture issuer.
const password = required('IDENTITY_TEST_USER_PASSWORD') // Disposable upstream user credential.
assert.equal(origin, 'http://127.0.0.1:18182')
assert.equal(issuer, 'http://127.0.0.1:18080/realms/identity-test')
assert.ok(
  !process.env.DEBUG && !process.env.PWDEBUG,
  'Native credential diagnostics must be disabled',
)
const expectedNode = (
  await readFile(new URL('../../.node-version', import.meta.url), 'utf8')
).trim()
assert.equal(process.versions.node, expectedNode.replace(/^v/, ''))
const dependency = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'))
const installed = JSON.parse(
  await readFile(new URL('../node_modules/playwright/package.json', import.meta.url), 'utf8'),
)
assert.equal(installed.version, dependency.devDependencies.playwright)
// Capture only rendered product pages whose address is free of authentication
// parameters. Provider pages, traces, and network payloads are never captured here.
const screenshots =
  process.env.GETTOK_NATIVE_SCREENSHOT_DIR || (await mkdtemp(join(tmpdir(), 'gettok-browser-')))
assert.ok(isAbsolute(screenshots), 'Native screenshot directory must be absolute')
await mkdir(screenshots, { recursive: true })

// Phase names expose a useful failure boundary without retaining sensitive page URLs.
// The process owns one browser and closes it during success, failure, or interruption.
let phase = 'launch' // Current bounded qualification phase.
let browser // Owned native browser process.
let interrupted = false // Native cancellation observation flag.

// interrupt closes the owned browser before a cancelled parent stops waiting for it.
// Playwright operations then reject and the normal failure path reports cancellation.
// Repeated close calls are safe and do not authorize any remaining browser action.
async function interrupt() {
  interrupted = true
  await browser?.close()
}
process.once('SIGINT', interrupt)
process.once('SIGTERM', interrupt)

// verifyStorage checks persistence from the harness without injecting the HttpOnly secret.
// Browser JavaScript supplies its observable storage only; comparisons with the opaque
// cookie happen in Node, so the test does not itself expose that credential to the page.
async function verifyStorage(page, session, cookie) {
  const visible = await page.evaluate(() => ({
    local: Object.entries(localStorage),
    session: Object.entries(sessionStorage),
    cookie: document.cookie,
    query: location.search,
    fragment: location.hash,
  }))
  const forbidden = ['auth_token', 'refresh_token', 'auth_user', 'token_expires_at', 'csrf_token']
  assert.ok(
    !visible.local.some(([key]) => forbidden.includes(key)),
    'Central authentication must not use legacy persistent keys',
  )
  assert.ok(
    !visible.session.some(([key]) => forbidden.includes(key)),
    'Central authentication must not use session storage credentials',
  )
  const persisted = JSON.stringify([visible.local, visible.session])
  assert.ok(!persisted.includes(session.csrf_token), 'CSRF proof must remain in memory')
  assert.ok(
    !persisted.includes(cookie.value),
    'Opaque authentication must not enter browser storage',
  )
  assert.ok(
    !visible.cookie.includes('gettok-central-test='),
    'The authentication cookie must remain HttpOnly',
  )
  assert.equal(visible.query, '')
  assert.equal(visible.fragment, '')
}

// controlIdentityNetwork requests one finite transition from the owning Go fixture.
// Node fetch carries no browser cookie jar. The fixed loopback route accepts no
// target input, and acknowledgement follows actual listener shutdown or restoration.
async function controlIdentityNetwork(action) {
  assert.ok(action === 'disconnect' || action === 'restore', 'Unknown native network action')
  const response = await fetch(`${origin}/__native/identity-network/${action}`, {
    method: 'POST',
    headers: { Origin: origin },
    redirect: 'error',
    signal: AbortSignal.timeout(10_000),
  })
  assert.ok(response.status === 200, 'Owned network transition did not complete')
  const report = await response.json()
  const expected = action === 'disconnect' ? 'disconnected' : 'restored'
  assert.ok(report.phase === expected, 'Owned network transition was not acknowledged')
}

try {
  browser = await chromium.launch({
    headless: true,
    executablePath: process.env.GETTOK_NATIVE_BROWSER_EXECUTABLE || undefined,
  })
  const context = await browser.newContext({ locale: 'en-US' })
  const page = await context.newPage()
  page.setDefaultTimeout(15_000)
  const pageErrors = [] // Unhandled page exceptions, without their potentially sensitive text.
  const frontendCallbacks = [] // Actual document destinations observed before SPA cleanup.
  let callbackRequests = 0 // Main-frame backend callback count, without URL output.
  let legacyRefreshRequests = 0 // Browser fallback attempts during network refusal.
  let homeStatsRequests = 0 // Requests made while landing page counters are disabled.
  page.on('request', (value) => {
    const destination = new URL(value.url())
    if (destination.origin !== origin) return
    if (
      destination.pathname === '/api/v1/auth/central/callback' &&
      value.isNavigationRequest() &&
      value.frame() === page.mainFrame()
    ) {
      callbackRequests += 1
    }
    if (destination.pathname === '/api/v1/auth/refresh') legacyRefreshRequests += 1
    if (destination.pathname === '/api/v1/marketplace/stats') homeStatsRequests += 1
  })
  page.on('pageerror', () => {
    pageErrors.push('page-error')
  })
  page.on('framenavigated', (frame) => {
    if (frame !== page.mainFrame()) return
    const destination = new URL(frame.url())
    if (destination.pathname === '/auth/central/callback') {
      frontendCallbacks.push(destination.href)
    }
  })

  // The fixture's configured operator name must remain distinct from the fixed
  // product footer and bundled logo. Read the actual embedded homepage first.
  phase = 'product-branding'
  await page.goto(`${origin}/home`, { waitUntil: 'domcontentloaded' })
  const footer = page.locator('footer')
  const credit = footer.locator('a[href="https://github.com/get-tok/get-tok"]')
  await credit.waitFor({ state: 'visible' })
  assert.equal((await credit.innerText()).trim(), 'Powered by GetTok')
  assert.equal(await credit.locator('img').getAttribute('src'), '/logo.svg')
  await footer
    .getByText('GetTok native qualification', { exact: true })
    .waitFor({ state: 'visible' })
  const mark = await context.request.get(`${origin}/logo.svg`)
  assert.equal(mark.status(), 200)
  assert.ok((await mark.text()).includes('<title id="title">GetTok</title>'))
  // The temporary counter switch removes the entire strip without requesting
  // its aggregate endpoint. Keep the normal marketplace and hero visible.
  for (const label of [
    'Today Total Tokens',
    'Historical Total Tokens',
    'Registered Users',
    'Supported Models',
    'Stats are temporarily unavailable',
  ]) {
    assert.equal(await page.getByText(label, { exact: true }).count(), 0)
  }
  assert.equal(homeStatsRequests, 0)

  // The actual decorative hero stays behind interactive content in both
  // themes. The canvas may use WebGL2 or the CSS fallback on CI hardware.
  phase = 'hero-light-tunnel'
  const backdrop = page.getByTestId('home-hero-backdrop')
  await backdrop.locator('canvas').waitFor({ state: 'visible' })
  assert.equal(await backdrop.getAttribute('aria-hidden'), 'true')
  assert.equal(
    await backdrop.evaluate((element) => getComputedStyle(element).pointerEvents),
    'none',
  )
  const initialPalette = await backdrop.getAttribute('data-palette')
  assert.ok(initialPalette === 'light' || initialPalette === 'dark')
  const otherPalette = initialPalette === 'light' ? 'dark' : 'light'
  await page.getByTestId('theme-toggle').click()
  await page
    .locator(`[data-testid="home-hero-backdrop"][data-palette="${otherPalette}"]`)
    .waitFor({ state: 'visible' })
  await page.getByTestId('theme-toggle').click()
  await page
    .locator(`[data-testid="home-hero-backdrop"][data-palette="${initialPalette}"]`)
    .waitFor({ state: 'visible' })
  await page.locator('main a[href="/login"]').first().click({ trial: true })

  // Compare real layout geometry rather than class names: the background must
  // cover the viewport width, overscan both vertical edges of the hero, and
  // leave the document free of horizontal overflow at each tested viewport.
  const verifyFullBleed = async () => {
    const geometry = await backdrop.evaluate((element) => {
      const bounds = element.getBoundingClientRect()
      const hero = element.closest('section').getBoundingClientRect()
      return {
        left: bounds.left,
        right: bounds.right,
        documentTop: bounds.top + window.scrollY,
        bottomOverscan: bounds.bottom - hero.bottom,
        viewportWidth: document.documentElement.clientWidth,
        documentWidth: document.documentElement.scrollWidth,
      }
    })
    assert.ok(Math.abs(geometry.left) <= 1, 'Hero backdrop must reach the left viewport edge')
    assert.ok(
      Math.abs(geometry.right - geometry.viewportWidth) <= 1,
      'Hero backdrop must reach the right viewport edge',
    )
    assert.ok(geometry.documentTop < 0, 'Hero backdrop must extend above the viewport top')
    assert.ok(geometry.bottomOverscan >= 64, 'Hero backdrop must extend below the hero content')
    assert.ok(geometry.documentWidth <= geometry.viewportWidth, 'No horizontal page overflow')
  }

  await verifyFullBleed()
  const originalViewport = page.viewportSize()
  assert.ok(originalViewport)
  await page.setViewportSize({ width: 375, height: 812 })
  await backdrop.locator('canvas').waitFor({ state: 'visible' })
  await verifyFullBleed()
  await page.locator('main h1').waitFor({ state: 'visible' })
  await page.setViewportSize(originalViewport)
  await page.screenshot({ path: join(screenshots, 'gettok-home-branding.png'), fullPage: true })

  phase = 'rendered-login'
  await page.goto(`${origin}/login`, { waitUntil: 'domcontentloaded' })
  await page
    .getByRole('button', { name: 'Sign in with Agent Teams TEST', exact: true })
    .waitFor({ state: 'visible' })
  await page
    .getByRole('heading', { name: 'GetTok native qualification', exact: true })
    .waitFor({ state: 'visible' })
  assert.ok((await page.title()).endsWith('GetTok native qualification'))
  assert.equal(await page.locator('link[rel="icon"]').getAttribute('href'), '/logo.svg')
  await page.screenshot({ path: join(screenshots, 'gettok-central-login.png'), fullPage: true })
  await page.getByRole('button', { name: 'Sign in with Agent Teams TEST', exact: true }).click()
  await page.locator('#username').waitFor({ state: 'visible' })
  const providerLocation = new URL(page.url())
  assert.ok(
    providerLocation.origin === new URL(issuer).origin &&
      providerLocation.pathname.startsWith('/realms/identity-test/'),
    'Credentials may be entered only at the pinned test provider',
  )

  phase = 'provider-and-callback'
  await page.locator('#username').fill('fixture-gettok')
  await page.locator('#password').fill(password)
  const bootstrapped = page.waitForResponse(
    (response) =>
      new URL(response.url()).origin === origin &&
      new URL(response.url()).pathname === '/api/v1/auth/central/session' &&
      response.status() === 200,
  )
  // Capture the real navigation before redirection; its URL and opaque binding
  // remain in memory, outside reports, screenshots, traces and assertion-value diffs.
  // Capture rejection becomes a fixed later assertion, preventing an unhandled
  // Playwright error from exposing request diagnostics while another phase fails.
  const originalCallback = page
    .waitForRequest((value) => {
      const destination = new URL(value.url())
      return (
        destination.origin === origin &&
        destination.pathname === '/api/v1/auth/central/callback' &&
        value.isNavigationRequest() &&
        value.frame() === page.mainFrame()
      )
    })
    .catch(() => null)
  await page.locator('#kc-login').click()
  const response = await bootstrapped
  const envelope = await response.json()
  assert.equal(envelope.code, 0)
  const session = envelope.data
  assert.equal(session.auth_mode, 'central')
  assert.ok(session.user.id > 0 && session.csrf_token.length > 0)
  assert.ok(!['access_token', 'refresh_token', 'id_token'].some((key) => key in session))
  assert.ok(
    frontendCallbacks.length > 0 &&
      frontendCallbacks.every((destination) => destination === `${origin}/auth/central/callback`),
    'The actual frontend callback must have the exact origin and no credentials or fragment',
  )
  await page.waitForURL((url) => url.origin === origin && url.pathname === '/dashboard')
  const cookie = (await context.cookies(origin)).find(
    (value) => value.name === 'gettok-central-test',
  )
  assert.ok(cookie?.httpOnly && cookie.sameSite === 'Lax' && cookie.path === '/')
  assert.ok(cookie.expires > 0, 'Central authentication requires an explicit cookie expiry')
  assert.ok(cookie.expires * 1000 <= Date.parse(session.expires_at) + 1000)
  await verifyStorage(page, session, cookie)
  await page.getByRole('button', { name: 'User menu', exact: true }).waitFor({ state: 'visible' })
  await page.screenshot({ path: join(screenshots, 'gettok-central-session.png'), fullPage: true })

  phase = 'callback-replay'
  assert.ok(callbackRequests === 1, 'Exactly one actual callback must be captured')
  const callback = await originalCallback
  assert.ok(callback, 'Original browser callback capture must complete')
  const originalCookie = (await callback.allHeaders()).cookie
  assert.ok(Boolean(originalCookie), 'Original transaction binding must be present')
  const callbackReplay = await request.newContext({ timeout: 15_000, maxRedirects: 0 })
  try {
    const repeated = await callbackReplay.get(callback.url(), {
      headers: { Cookie: originalCookie },
    })
    assert.ok(repeated.status() === 302, 'Consumed callback must redirect to a fixed failure')
    assert.ok(
      repeated.headers().location === '/auth/central/callback?error=authentication_failed',
      'Consumed callback must expose only its fixed failure destination',
    )
    assert.ok(
      !repeated
        .headersArray()
        .some(
          (value) =>
            value.name.toLowerCase() === 'set-cookie' && value.value.startsWith(`${cookie.name}=`),
        ),
      'Replay must not issue a product session',
    )
  } finally {
    // Keep replay response-cookie changes separate from the actual browser jar,
    // then dispose its owned context before checking the browser's original session.
    await callbackReplay.dispose()
  }
  const retained = await context.request.get(`${origin}/api/v1/auth/central/session`)
  assert.ok(retained.status() === 200, 'Original browser session must survive callback replay')
  const retainedSession = (await retained.json()).data
  assert.equal(retainedSession.user.id, session.user.id)
  assert.equal(retainedSession.expires_at, session.expires_at)

  phase = 'identity-network-unavailable'
  const originalDeadline = Date.parse(session.expires_at)
  // Keep proof outside the five-second clock uncertainty margin, preventing
  // natural expiry from supplying the expected authority-network failure category.
  assert.ok(
    Date.now() + 5000 < originalDeadline,
    'Original session must be live before network refusal',
  )
  const fallbackBefore = legacyRefreshRequests
  await controlIdentityNetwork('disconnect')
  for (const path of ['/api/v1/auth/central/session', '/api/v1/auth/me']) {
    const denied = await context.request.get(`${origin}${path}`, {
      headers: { 'X-CSRF-Token': session.csrf_token },
      maxRedirects: 0,
    })
    assert.ok(denied.status() === 503, 'Identity network failure must remain unavailable')
    assert.ok(
      (await denied.json()).code === 'CENTRAL_UNAVAILABLE',
      'Expected fixed unavailable code',
    )
    assert.ok(
      !denied.headersArray().some((value) => value.name.toLowerCase() === 'set-cookie'),
      'Unavailable authority must not change browser credentials',
    )
  }
  // Capture errors remain inside the bounded phase diagnostic. A separate fixed
  // assertion still requires the actual response rather than treating missing evidence as success.
  const unavailable = page
    .waitForResponse(
      (value) =>
        new URL(value.url()).pathname === '/api/v1/auth/central/session' && value.status() === 503,
    )
    .catch(() => null)
  await page.reload({ waitUntil: 'domcontentloaded' })
  assert.ok(await unavailable, 'Actual browser restoration must observe authority unavailability')
  await page.waitForURL(
    (url) =>
      url.origin === origin &&
      url.pathname === '/login' &&
      url.search === '?error=temporarily_unavailable',
  )
  assert.equal(legacyRefreshRequests, fallbackBefore)
  assert.ok(Date.now() + 5000 < originalDeadline, 'Expiry must not substitute for network refusal')

  phase = 'identity-network-recovery'
  await controlIdentityNetwork('restore')
  const recovered = await context.request.get(`${origin}/api/v1/auth/central/session`)
  assert.ok(
    recovered.status() === 200,
    'Same browser cookie must recover after network restoration',
  )
  const recoveredSession = (await recovered.json()).data
  assert.equal(recoveredSession.user.id, session.user.id)
  assert.equal(recoveredSession.expires_at, session.expires_at)
  await page.goto(`${origin}/dashboard`, { waitUntil: 'domcontentloaded' })
  await page.getByRole('button', { name: 'User menu', exact: true }).waitFor({ state: 'visible' })
  await verifyStorage(page, recoveredSession, cookie)

  phase = 'protected-profile-and-csrf'
  const profile = await context.request.get(`${origin}/api/v1/auth/me`, {
    headers: { 'X-CSRF-Token': session.csrf_token },
  })
  assert.equal(profile.status(), 200)
  const identity = await profile.json()
  assert.equal(identity.data.id, session.user.id)
  assert.equal(identity.data.balance, 17)
  for (const headers of [{}, { 'X-CSRF-Token': 'incorrect-session-proof' }]) {
    const status = await page.evaluate(async (requestHeaders) => {
      const result = await fetch('/api/v1/auth/central/logout', {
        method: 'POST',
        headers: requestHeaders,
        credentials: 'include',
      })
      await result.arrayBuffer()
      return result.status
    }, headers)
    assert.equal(status, 403)
  }
  const mismatchedRead = await context.request.get(`${origin}/api/v1/auth/me`, {
    headers: { 'X-CSRF-Token': 'another-tab-session-proof' },
  })
  assert.equal(mismatchedRead.status(), 403)
  // Another tab can replace a shared cookie while this document retains a legacy
  // view. Protected reads must require the document's matching session proof too.
  const unboundRead = await context.request.get(`${origin}/api/v1/auth/me`)
  assert.equal(unboundRead.status(), 403)

  phase = 'reload-restoration'
  const restored = page.waitForResponse(
    (value) =>
      new URL(value.url()).pathname === '/api/v1/auth/central/session' && value.status() === 200,
  )
  await page.reload({ waitUntil: 'domcontentloaded' })
  const restoredBody = await (await restored).json()
  assert.equal(restoredBody.data.user.id, session.user.id)
  assert.equal(restoredBody.data.expires_at, session.expires_at)
  await page.getByRole('button', { name: 'User menu', exact: true }).waitFor({ state: 'visible' })
  await verifyStorage(page, restoredBody.data, cookie)

  phase = 'confirmed-logout'
  const logoutCookie = (await context.cookies(origin)).find(
    (value) => value.name === 'gettok-central-test',
  )
  assert.ok(logoutCookie, 'The restored session must still have its authentication cookie')
  const replayHeaders = {
    Cookie: `${logoutCookie.name}=${logoutCookie.value}`,
    'X-CSRF-Token': restoredBody.data.csrf_token,
  }
  // Browser logout mutates its shared cookie jar. Keep a separate request context and
  // prove the captured credential pair is admitted before requiring its later rejection.
  const replay = await request.newContext({ timeout: 15_000, maxRedirects: 0 })
  try {
    const admitted = await replay.get(`${origin}/api/v1/auth/me`, { headers: replayHeaders })
    assert.equal(admitted.status(), 200)
    assert.equal((await admitted.json()).data.id, session.user.id)
    const revoked = page.waitForResponse(
      (value) =>
        new URL(value.url()).pathname === '/api/v1/auth/central/logout' &&
        value.request().method() === 'POST' &&
        value.status() === 200,
    )
    await page.getByRole('button', { name: 'User menu', exact: true }).click()
    await page.getByRole('button', { name: 'Logout', exact: true }).click()
    await revoked
    await page.waitForURL((url) => url.origin === origin && url.pathname === '/login')
    const denied = await context.request.get(`${origin}/api/v1/auth/me`)
    assert.equal(denied.status(), 401)

    phase = 'revoked-cookie-replay'
    // Keep the issued deadline live across replay so natural expiry during logout
    // or navigation cannot substitute for evidence of explicit server revocation.
    const replayDeadline = Date.parse(restoredBody.data.expires_at)
    assert.ok(Date.now() < replayDeadline, 'The captured session must be unexpired before replay')
    const replayed = await replay.get(`${origin}/api/v1/auth/me`, { headers: replayHeaders })
    assert.equal(replayed.status(), 401)
    assert.ok(
      Date.now() < replayDeadline,
      'The captured session must stay unexpired through replay',
    )
  } finally {
    // The replay context owns response bodies and retained cookies independently of
    // the browser. Dispose it even when an admission or revocation assertion fails.
    await replay.dispose()
  }
  assert.equal(
    pageErrors.length,
    0,
    'The actual authentication interface must not throw unhandled errors',
  )
  assert.equal(interrupted, false)
  process.stdout.write(
    `${JSON.stringify({
      nativeGetTokBrowser: 'passed',
      browser: browser.version(),
      playwright: installed.version,
      renderedLogin: true,
      productBranding: true,
      homeCountersHidden: true,
      heroLightTunnel: true,
      callbackWithoutCredentials: true,
      callbackReplayRejected: true,
      identityNetworkUnavailableDenied: true,
      identityNetworkRecoveryPreservesDeadline: true,
      cookieHttpOnly: true,
      memoryOnlySession: true,
      csrfRejected: true,
      reloadPreservesDeadline: true,
      logoutRevoked: true,
      independentContinuity: 'not-admitted',
    })}\n`,
  )
} catch {
  process.stderr.write(`${JSON.stringify({ nativeGetTokBrowser: 'failed', phase, interrupted })}\n`)
  process.exitCode = 1
} finally {
  await browser?.close()
  process.removeListener('SIGINT', interrupt)
  process.removeListener('SIGTERM', interrupt)
}
