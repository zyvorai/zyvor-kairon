// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { passwordCommands, resetCommands } from '../lib/passwordHelp';
import CopyButton from './CopyButton';

function CommandRow({ where, command }: { where: string; command: string }) {
  return (
    <div className="loginhelp-cmd">
      <small>{where}</small>
      <div>
        <code tabIndex={0} aria-label={`${where}: ${command}`}>{command}</code>
        <CopyButton value={command} label={`Copy command: ${where}`} />
      </div>
    </div>
  );
}

// PasswordHelp tells someone who has never used Kubernetes where the password
// is and how to get a new one. It is static text: nothing comes from the
// server and no secret is shown.
export default function PasswordHelp({ loginEnabled }: { loginEnabled: boolean }) {
  const reset = resetCommands(loginEnabled);
  return (
    <details className="loginhelp">
      <summary>Where is my password?</summary>
      <p>
        {loginEnabled
          ? 'The user name is admin. Kairon made a random password when it was installed and kept it for you.'
          : 'This server signs in with a shared token. Enter it as the password.'}
      </p>
      <ol className="loginhelp-steps">
        <li>Open a terminal on the machine you installed Kairon from, or on the Kairon host.</li>
        <li>Copy the command that matches how you installed it, paste it, and press Enter.</li>
        <li>
          {loginEnabled
            ? 'The text it prints is the password. Paste it above.'
            : 'The text it prints is the token. Paste it above as the password.'}
        </li>
      </ol>
      {passwordCommands(loginEnabled).map((c) => (
        <CommandRow key={c.where} {...c} />
      ))}
      <p>
        The installer also saved a copy: <code>/root/kairon-dashboard-credentials.txt</code> on a host install
        (root only), or <code>kairon-dashboard-credentials.txt</code> in your home folder after{' '}
        <code>kaironctl install</code>. Those commands use the default names; use yours if you changed them.
      </p>
      {reset.length > 0 && (
        <div className="loginhelp-forgot" role="group" aria-label="Forgot it?">
          <strong>Forgot it? Make a new one.</strong>
          <p>This sets a new random password, prints it once and restarts the dashboard.</p>
          {reset.map((c) => (
            <CommandRow key={c.where} {...c} />
          ))}
        </div>
      )}
      <p>For a named account or SSO, ask your administrator.</p>
    </details>
  );
}
