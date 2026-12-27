// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { LogOut, Menu, Monitor, Moon, Search, Sun, UserCog, X } from 'lucide-react';
import { useEffect, useReducer, useRef, useState } from 'react';
import { CLOSED, isOutsideMenu, menuReducer } from '../lib/menu';
import { api } from '../api';
import { allNamespaces, allowedNamespace, currentNamespace, setAllNamespaces, setNamespace } from '../lib/namespace';
import { leavesMigration } from '../lib/route';
import { NAV, NavItem, Page } from '../lib/nav';
import { applyTheme, nextTheme, storedTheme, Theme } from '../lib/theme';
import { iconFor } from './navIcons';
import Logo from './Logo';

export default function GlobalNav({
  page,
  go,
  username,
  health,
  onSearch,
  onSignOut,
}: {
  page: Page;
  go: (p: Page) => void;
  username?: string;
  health: 'ok' | 'bad' | 'unknown';
  onSearch: () => void;
  onSignOut: () => void;
}) {
  const [menu, dispatch] = useReducer(menuReducer, CLOSED);
  const open = menu.open;
  const triggers = useRef<Record<string, HTMLButtonElement | null>>({});
  const focusFirst = useRef(false);
  const [user, setUser] = useState(false);
  const [mobile, setMobile] = useState(false);
  const [theme, setTheme] = useState<Theme>(storedTheme());
  const closeTimer = useRef<number | undefined>(undefined);
  const menuRef = useRef(menu);
  menuRef.current = menu;
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const namespace = currentNamespace();
  const all = allNamespaces();

  // The namespaces this operator may use, for the nav selector.
  useEffect(() => {
    let alive = true;
    api<string[]>('/api/v1/namespaces')
      .then((list) => {
        if (!alive) return;
        setNamespaces(list ?? []);
        setNamespace(allowedNamespace(currentNamespace(), list ?? []));
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      // Escape returns focus to the trigger that opened the menu.
      if (menuRef.current.open) triggers.current[menuRef.current.open]?.focus();
      dispatch({ type: 'close' });
      setUser(false);
      setMobile(false);
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, []);

  // A menu belongs to the page it was opened on: a route change by any means
  // (back button, a link, a typed address) closes it, and so does pressing or
  // focusing anything outside the bar and the menu itself.
  useEffect(() => {
    const closeAll = () => {
      window.clearTimeout(closeTimer.current);
      dispatch({ type: 'close' });
      setUser(false);
      setMobile(false);
    };
    window.addEventListener('hashchange', closeAll);
    return () => window.removeEventListener('hashchange', closeAll);
  }, []);
  useEffect(() => {
    if (!open) return;
    const outside = (e: Event) => {
      if (isOutsideMenu(e.target as Element | null)) dispatch({ type: 'close' });
    };
    document.addEventListener('pointerdown', outside);
    document.addEventListener('focusin', outside);
    return () => {
      document.removeEventListener('pointerdown', outside);
      document.removeEventListener('focusin', outside);
    };
  }, [open]);

  // Keyboard-opened menus move focus to their first item.
  useEffect(() => {
    if (open && focusFirst.current) {
      focusFirst.current = false;
      document.querySelector<HTMLElement>('.mega .mega-item')?.focus();
    }
  }, [open]);

  function pick(p: Page) {
    dispatch({ type: 'close' });
    setUser(false);
    setMobile(false);
    go(p);
  }
  function setT(t: Theme) {
    setTheme(t);
    applyTheme(t);
  }
  const openGroup = NAV.find((g) => g.group === open);
  const showMenu = (g: string) => {
    window.clearTimeout(closeTimer.current);
    dispatch({ type: 'hover', group: g });
  };
  const hideMenu = () => {
    window.clearTimeout(closeTimer.current);
    closeTimer.current = window.setTimeout(() => dispatch({ type: 'leave' }), 120);
  };
  const activeGroup = NAV.find((g) => (g.items as readonly NavItem[]).some((i) => i.id === page))?.group;

  return (
    <>
      <nav className="gn" aria-label="Primary" onMouseLeave={hideMenu}>
        <button className="gn-burger icon ghost" onClick={() => setMobile((m) => !m)} aria-label="Menu">
          {mobile ? <X size={18} /> : <Menu size={18} />}
        </button>
        <button className="gn-brand" onClick={() => pick('overview')} aria-label="KAIRON by Zyvor, home">
          <Logo size={22} className="gn-mark" />
          KAIRON <small>by Zyvor</small>
        </button>

        <div className="gn-links">
          {NAV.map((g) =>
            g.items.length === 1 ? (
              <button
                key={g.group}
                className={'gn-link' + (activeGroup === g.group ? ' active' : '')}
                onClick={() => pick(g.items[0].id as Page)}
                onMouseEnter={() => (window.clearTimeout(closeTimer.current), dispatch({ type: 'leave' }))}
              >
                {g.group === 'Overview' ? 'Overview' : g.items[0].label}
              </button>
            ) : (
              <button
                key={g.group}
                className={'gn-link' + (open === g.group ? ' open' : '') + (activeGroup === g.group ? ' active' : '')}
                aria-expanded={open === g.group}
                aria-haspopup="true"
                aria-controls="gn-mega"
                ref={(el) => void (triggers.current[g.group] = el)}
                onMouseEnter={() => showMenu(g.group)}
                onClick={(e) => {
                  window.clearTimeout(closeTimer.current);
                  // detail 0 is a keyboard activation (Enter/Space).
                  if (e.detail === 0 && open !== g.group) focusFirst.current = true;
                  dispatch({ type: 'click', group: g.group });
                }}
                onKeyDown={(e) => {
                  if (e.key === 'ArrowDown') {
                    e.preventDefault();
                    focusFirst.current = true;
                    if (open === g.group) document.querySelector<HTMLElement>('.mega .mega-item')?.focus();
                    else dispatch({ type: 'key-toggle', group: g.group });
                  }
                }}
              >
                {g.group}
              </button>
            ),
          )}
        </div>

        <div className="gn-right">
          <label className="gn-ns" title="Namespace the dashboard works in">
            <span>ns</span>
            <select
              aria-label="Namespace"
              value={all ? '_all' : namespace}
              onChange={(e) => {
                if (leavesMigration(window.location.hash, currentNamespace(), e.target.value)) {
                  window.history.replaceState(null, '', '#/migrations');
                }
                if (e.target.value === '_all') {
                  setAllNamespaces(true);
                } else {
                  setAllNamespaces(false);
                  setNamespace(e.target.value);
                }
              }}
            >
              <option value="_all">All namespaces</option>
              {[...new Set([namespace, ...namespaces])].map((ns) => (
                <option key={ns} value={ns}>
                  {ns}
                </option>
              ))}
            </select>
          </label>
          <button className="gn-search" onClick={onSearch} aria-label="Search ⌘K" aria-keyshortcuts="Meta+K Control+K">
            <Search size={14} />
            <span>Search</span>
            <kbd>⌘K</kbd>
          </button>
          <button
            className="icon ghost gn-theme"
            onClick={() => setT(nextTheme(theme))}
            aria-label={`Theme: ${theme}. Switch to ${nextTheme(theme)}`}
            title={`Theme: ${theme} (click for ${nextTheme(theme)})`}
          >
            {theme === 'dark' ? <Moon size={16} /> : theme === 'light' ? <Sun size={16} /> : <Monitor size={16} />}
          </button>
          <span className={'live-dot ' + health} title={health === 'ok' ? 'Control plane reachable' : health === 'bad' ? 'Control plane unreachable' : 'Checking…'} />
          <button className="icon ghost" onClick={() => setUser((u) => !u)} aria-label="Account menu" aria-expanded={user}>
            <span className="loginavatar" style={{ width: 26, height: 26, fontSize: 12 }}>{username ? username.charAt(0).toUpperCase() : <UserCog size={14} />}</span>
          </button>
        </div>
      </nav>

      {openGroup && (
        <>
          <div className="mega-scrim" onMouseEnter={hideMenu} onClick={() => dispatch({ type: 'close' })} />
          <div className="mega" id="gn-mega" data-tone={openGroup.tone} onMouseEnter={() => showMenu(openGroup.group)} onMouseLeave={hideMenu}>
            <nav
              className="mega-inner"
              aria-label={openGroup.group}
              onKeyDown={(e) => {
                const items = Array.from(e.currentTarget.querySelectorAll<HTMLElement>('.mega-item'));
                const i = items.indexOf(document.activeElement as HTMLElement);
                const move = e.key === 'ArrowDown' || e.key === 'ArrowRight' ? 1 : e.key === 'ArrowUp' || e.key === 'ArrowLeft' ? -1 : 0;
                if (move) {
                  e.preventDefault();
                  items[(i + move + items.length) % items.length]?.focus();
                }
              }}
            >
              <span className="eyebrow">{openGroup.group}</span>
              <div className="mega-grid">
                {(openGroup.items as readonly NavItem[]).map((it, i) => (
                  <button key={it.id} className="mega-item" style={{ ['--i' as string]: i }} onClick={() => pick(it.id as Page)}>
                    {iconFor(it.id)}
                    <div>
                      <b>{it.label}</b>
                      <span>{it.blurb}</span>
                    </div>
                  </button>
                ))}
              </div>
            </nav>
          </div>
        </>
      )}

      {user && (
        <>
          <div style={{ position: 'fixed', inset: 0, zIndex: 250 }} onClick={() => setUser(false)} />
          <div className="menu" role="dialog" aria-label="Account">
            <div className="menu-head">
              <b>{username || 'Signed in'}</b>
              <span>{window.location.host}</span>
            </div>
            <button className="menu-item" onClick={() => pick('account')}>
              <UserCog size={16} /> Account
            </button>
            <div className="seg" role="group" aria-label="Theme">
              {(['dark', 'light', 'system'] as Theme[]).map((t) => (
                <button key={t} className={theme === t ? 'on' : ''} onClick={() => setT(t)}>
                  {t === 'dark' ? <Moon size={12} /> : t === 'light' ? <Sun size={12} /> : null} {t}
                </button>
              ))}
            </div>
            <button className="menu-item" onClick={onSignOut}>
              <LogOut size={16} /> Sign out
            </button>
          </div>
        </>
      )}

      {mobile && (
        <nav className="mobile-sheet" aria-label="All pages">
          {NAV.map((g) => (
            <div key={g.group} data-tone={g.tone}>
              <h4>{g.group}</h4>
              {(g.items as readonly NavItem[]).map((it) => (
                <button key={it.id} className="mega-item" style={{ opacity: 1, animation: 'none' }} onClick={() => pick(it.id as Page)}>
                  {iconFor(it.id)}
                  <div><b>{it.label}</b><span>{it.blurb}</span></div>
                </button>
              ))}
            </div>
          ))}
        </nav>
      )}
    </>
  );
}
