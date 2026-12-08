// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { currentNamespace } from '../lib/namespace';
import SetupSteps from './SetupSteps';

// NotInDashboard says why a list is read-only (or partly so) and how to make
// the change instead: kairon-ui's ClusterRole lacks the verb. open shows the
// command straight away, for a list that is still empty.
export default function NotInDashboard({ what, verbs = 'created, changed or deleted', why, yaml, open }: { what: string; verbs?: string; why: string; yaml: string; open?: boolean }) {
  const example = yaml.replace('namespace: default', `namespace: ${currentNamespace()}`);
  return (
    <div className="notindashboard">
      <p className="help">
        {what} cannot be {verbs} here. {why}
      </p>
      <SetupSteps
        open={open}
        setup={{
          title: 'Create one with kubectl',
          steps: [{ text: 'Edit this example, then run it. kubectl edit and kubectl delete change or remove the object later.', code: `kubectl apply -f - <<'EOF'\n${example}\nEOF` }],
        }}
      />
    </div>
  );
}
