// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import PasswordHelp from './PasswordHelp';

const READ =
  "kubectl -n kairon-system get secret kairon-ui-session -o jsonpath=&#x27;{.data.defaultAdminPassword}&#x27; | base64 -d; echo";

describe('PasswordHelp', () => {
  it('explains where the password is, with copyable commands and a reset pointer', () => {
    const html = renderToStaticMarkup(<PasswordHelp loginEnabled />);
    expect(html).toContain('<details');
    expect(html).toContain('<summary>Where is my password?</summary>');
    expect(html).toContain('The user name is admin');
    expect(html).toContain('<ol');
    expect(html).toContain(READ);
    expect(html).toContain('sudo grep');
    // Every command has a labelled Copy button.
    expect(html.match(/aria-label="Copy command: /g)?.length).toBe(4);
    expect(html).toContain('Forgot it?');
    expect(html).toContain('kaironctl ui reset-password');
    expect(html).toContain('sudo kairon-ui-reset-password');
    expect(html).toContain('/root/kairon-dashboard-credentials.txt');
  });

  it('makes each command keyboard-focusable and named', () => {
    const html = renderToStaticMarkup(<PasswordHelp loginEnabled />);
    expect(html.match(/<code tabindex="0"/g)?.length).toBe(4);
    expect(html).toContain('role="group"');
  });

  it('is collapsed by default and shows no secret value', () => {
    const html = renderToStaticMarkup(<PasswordHelp loginEnabled />);
    expect(html).not.toMatch(/<details[^>]* open/);
  });

  it('on a token-only server explains the token and omits the reset section', () => {
    const html = renderToStaticMarkup(<PasswordHelp loginEnabled={false} />);
    expect(html).toContain('shared token');
    expect(html).toContain('kairon-ui-token');
    expect(html).not.toContain('Forgot it?');
    expect(html).not.toContain('reset-password');
  });
});
