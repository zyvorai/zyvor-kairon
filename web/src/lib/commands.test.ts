// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { cliFor, CliRequest, shellQuote } from './commands';
import fixtures from './commands.fixtures.json';

describe('cliFor', () => {
  // internal/uiapi/commandparity_test.go checks these same commands against
  // the API routes.
  it.each(fixtures.map((f) => [f.name, f] as const))('%s', (_, f) => {
    const cli = cliFor(f as unknown as CliRequest);
    expect(cli.command).toBe(f.command);
    expect(cli.exact).toBe(f.exact);
  });

  it('quotes everything a shell would act on', () => {
    for (const s of ['a b', '$(x)', '`x`', "it's", '=ls', '~root', 'a;b', 'a|b', 'a&b', 'a>b', '*', '', 'a\nb', '#c', '!x', '{a,b}', '\\']) {
      expect(shellQuote(s).startsWith("'"), JSON.stringify(s)).toBe(true);
    }
    expect(shellQuote('node-1.example:22')).toBe('node-1.example:22');
  });

  const create = (extra: object) =>
    cliFor({ method: 'POST', path: '/api/v1/machines', ns: 'a', body: { name: 'm', image: '/i', ...extra } });

  it('leaves out first-boot commands and anything that is not a public key', () => {
    const cli = create({ runCmd: ['curl -H "Authorization: Bearer s3cret" x'], sshAuthorizedKeys: ['-----BEGIN OPENSSH PRIVATE KEY----- s3cret'] });
    expect(cli.exact).toBe(false);
    expect(cli.command).not.toContain('s3cret');
    expect(cli.note).toMatch(/Left out/);
  });

  it('says so when there is no equivalent', () => {
    expect(create({ image: '', uploadedImage: 'u' }).command).toBeUndefined();
    expect(cliFor({ method: 'POST', path: '/api/v1/machines/a/m/nics', body: { action: 'add', name: '--help', bridge: 'br0' } }).command).toBeUndefined();
    expect(cliFor({ method: 'POST', path: '/api/v1/machines/a/m/console/ticket' }).command).toBeUndefined();
  });

  it('gives a manifest for a registry image', () => {
    const cli = create({ image: '', ociImage: 'quay.io/x/y:1', digest: 'sha256:abc' });
    expect(cli.command).toContain("kubectl create -f - <<'EOF'");
    expect(cli.command).toContain('"oci": "quay.io/x/y:1"');
  });
});
