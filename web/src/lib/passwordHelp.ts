// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Generic read commands for the sign-in page. They name only the chart's and
// the host installer's default locations, never a value.
export interface PasswordCommand {
  where: string;
  command: string;
}

export function passwordCommands(loginEnabled: boolean): PasswordCommand[] {
  const secret = loginEnabled ? 'kairon-ui-session' : 'kairon-ui-token';
  const key = loginEnabled ? 'defaultAdminPassword' : 'token';
  const envKey = loginEnabled ? 'KAIRON_UI_DEFAULT_ADMIN_PASSWORD' : 'KAIRON_UI_TOKEN';
  return [
    {
      where: 'Kubernetes (Helm)',
      command: `kubectl -n kairon-system get secret ${secret} -o jsonpath='{.data.${key}}' | base64 -d; echo`,
    },
    {
      where: 'Host install (deploy-remote.sh), run on the host',
      command: `sudo grep '^${envKey}=' /etc/kairon/kairon-ui.env`,
    },
  ];
}
