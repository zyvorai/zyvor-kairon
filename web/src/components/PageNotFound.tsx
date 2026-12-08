// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// PageNotFound answers an address that names no page, instead of quietly
// showing the Overview.
export default function PageNotFound({ path }: { path: string }) {
  return (
    <div className="card" role="alert">
      <div className="empty">
        <h1>Page not found</h1>
        <p>There is no page at #/{path}.</p>
        <p>
          <a href="#/overview">Go to the Overview</a>
        </p>
      </div>
    </div>
  );
}
