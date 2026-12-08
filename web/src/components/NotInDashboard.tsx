// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import SetupSteps from './SetupSteps';

// NotInDashboard says why a list is read-only (or partly so) and how to make
// the change instead: kairon-ui's ClusterRole lacks the verb.
export default function NotInDashboard({ what, verbs = 'created, changed or deleted', why, yaml }: { what: string; verbs?: string; why: string; yaml: string }) {
  return (
    <div className="notindashboard">
      <p className="help">
        {what} cannot be {verbs} here. {why}
      </p>
      <SetupSteps
        setup={{
          title: 'Do it with kubectl',
          steps: [
            { text: 'Save an example like this one, edit it, and apply it.', code: yaml },
            { text: 'Apply it. kubectl edit and kubectl delete change or remove it later.', code: 'kubectl apply -f object.yaml' },
          ],
        }}
      />
    </div>
  );
}
