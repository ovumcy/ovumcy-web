import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { expect, test } from './support/fixtures';
import {
  createCredentials,
  expectInlineRegisterRecoveryStep,
  requestSubmitForm,
} from './support/auth-helpers';

// The shared server runs with open sign-up and is never empty, so this spec
// starts one of its own: the default sign-up mode over a new database.

async function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const probe = createServer();
    probe.once('error', reject);
    probe.listen(0, '127.0.0.1', () => {
      const address = probe.address();
      probe.close(() => {
        if (address === null || typeof address === 'string') {
          reject(new Error('no free port'));
          return;
        }
        resolve(address.port);
      });
    });
  });
}

function ownServerEnv(port: number, databasePath: string): NodeJS.ProcessEnv {
  const inherited = ['PATH', 'Path', 'SystemRoot', 'TEMP', 'TMP', 'TMPDIR', 'HOME', 'USERPROFILE'];
  const env: NodeJS.ProcessEnv = {};
  for (const name of inherited) {
    const value = process.env[name];
    if (value !== undefined) {
      env[name] = value;
    }
  }
  return {
    ...env,
    SECRET_KEY: randomBytes(32).toString('hex'),
    DB_DRIVER: 'sqlite',
    DB_PATH: databasePath,
    PORT: String(port),
    LISTEN_ADDRESS: '127.0.0.1',
    TZ: 'UTC',
    COOKIE_SECURE: 'false',
    CALENDAR_FEED_FENCE_OPTOUT: 'true',
  };
}

async function stop(server: ChildProcess): Promise<void> {
  if (server.exitCode !== null || server.signalCode !== null) {
    return;
  }
  const exited = new Promise<void>((resolve) => server.once('exit', () => resolve()));
  server.kill();
  await exited;
}

test('the first account of a server needs the code that the server prints', async ({
  browser,
  browserErrors,
}) => {
  // Builds and starts a server of its own, then hashes one password.
  test.setTimeout(180_000);

  const directory = mkdtempSync(join(tmpdir(), 'ovumcy-setup-code-'));
  const binary = join(directory, process.platform === 'win32' ? 'ovumcy.exe' : 'ovumcy');
  execFileSync(process.env.E2E_GO_BINARY ?? 'go', ['build', '-o', binary, './cmd/ovumcy'], {
    stdio: 'pipe',
  });
  const port = await freePort();
  const env = ownServerEnv(port, join(directory, 'ovumcy.db'));
  const server = spawn(binary, [], { env, stdio: 'ignore' });
  const context = await browser.newContext({ baseURL: `http://127.0.0.1:${port}` });
  browserErrors.watch(context);

  try {
    await expect
      .poll(async () => {
        try {
          return (await context.request.get('/healthz')).status();
        } catch {
          return 0;
        }
      }, { timeout: 60_000 })
      .toBe(200);

    const page = await context.newPage();
    const account = createCredentials('setup-code');
    const submit = async (code: string): Promise<void> => {
      await page.locator('#register-setup-code').fill(code);
      await page.locator('#register-email').fill(account.email);
      await page.locator('#register-password').fill(account.password);
      await page.locator('#register-confirm-password').fill(account.password);
      await page.locator('#register-consent').check();
      await requestSubmitForm(page.locator('#register-form'));
    };

    await page.goto('/register');
    await submit('AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA');
    await expect(
      page.locator('[data-auth-server-error][data-error-key="auth.error.setup_code_invalid"]')
    ).toBeVisible();
    await expect(page.locator('#register-setup-code')).toHaveAttribute('aria-invalid', 'true');
    await expect(page.locator('#register-setup-code')).toHaveValue('');

    // A slow query logs a line of its own to the same output.
    const printed = execFileSync(binary, ['setup-code'], { env, encoding: 'utf8' });
    const code = /^[A-Z2-7]{4}(?:-[A-Z2-7]{4}){6}$/m.exec(printed.replaceAll('\r', ''))?.[0];
    expect(code).toBeDefined();
    await submit(code ?? '');
    await expectInlineRegisterRecoveryStep(page);
  } finally {
    await context.close();
    await stop(server);
    rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
});
