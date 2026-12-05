// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { passwordCommands } from '../lib/passwordHelp';
import CopyButton from './CopyButton';

// PasswordHelp tells someone without a credential how an operator with access to
// the cluster or the host reads it. It is static text: nothing comes from the
// server and no secret is shown.
export default function PasswordHelp({ loginEnabled }: { loginEnabled: boolean }) {
  return (
    <details className="loginhelp">
      <summary>Don&rsquo;t have a password?</summary>
      <p>
        {loginEnabled
          ? 'A default install signs in as admin with a random password. Read it with:'
          : 'This server signs in with a shared token. Enter it as the password. Read it with:'}
      </p>
      {passwordCommands(loginEnabled).map((c) => (
        <div key={c.where} className="loginhelp-cmd">
          <small>{c.where}</small>
          <div>
            <code>{c.command}</code>
            <CopyButton value={c.command} label={`Copy command: ${c.where}`} />
          </div>
        </div>
      ))}
      <p>
        These are the default names; use yours if the install differs. For a named account or SSO, ask your
        administrator.
      </p>
    </details>
  );
}
