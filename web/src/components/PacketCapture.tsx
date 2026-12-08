// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useRef, useState } from 'react';
import { api, apiErrorText, apiJSON, downloadFile } from '../api';
import { ApiError } from '../lib/errors';
import { Capture, captureList, captureOutcome, captureSummary, captureToken, filterError, followCapture, MAX_CAPTURE_SECONDS, secondsError } from '../lib/capture';
import { Field } from './JsonTerminal';
import { Section } from './Tabs';

interface Note {
  text: string;
  failed?: boolean;
}

export function CaptureList({ captures, onDownload }: { captures: Capture[]; onDownload: (c: Capture) => void }) {
  return (
    <ul className="oplist">
      {captures.map((c) => (
        <li key={c.token}>
          <span>
            <code>{c.token.slice(0, 8)}</code> {captureSummary(c)}
          </span>
          <button className="sm" disabled={c.state === 'running'} title={c.state === 'running' ? 'Still capturing' : undefined} onClick={() => onDownload(c)}>
            Download .pcap
          </button>
        </li>
      ))}
    </ul>
  );
}

// The Network tab's packet capture. Whether a Machine can be captured at all is
// FluxVM's call, so its refusal is what gets shown.
export default function PacketCapture({ namespace, name }: { namespace: string; name: string }) {
  const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/network-capture`;
  const [form, setForm] = useState({ seconds: String(MAX_CAPTURE_SECONDS), filter: '' });
  const [captures, setCaptures] = useState<Capture[]>();
  const [note, setNote] = useState<Note>();
  const [listError, setListError] = useState('');
  // The list is refused outright (no runtime, not allowed, relay off): a start would be too.
  const [unavailable, setUnavailable] = useState(false);
  const [busy, setBusy] = useState(false);
  const gone = useRef(false);

  const list = async () => captureList(await api<Capture[] | { items?: Capture[] }>(base));
  const refresh = () =>
    list()
      .then((c) => (setCaptures(c), setListError(''), setUnavailable(false)))
      .catch((e) => {
        setListError(`Captures could not be listed: ${apiErrorText(e)}`);
        setUnavailable(e instanceof ApiError && [403, 409, 501].includes(e.status));
      });

  useEffect(() => {
    gone.current = false;
    refresh();
    return () => {
      gone.current = true;
    };
  }, [base]);

  const secondsErr = secondsError(form.seconds);
  const filterErr = filterError(form.filter);
  const running = !!captures?.some((c) => c.state === 'running');

  async function start() {
    const token = captureToken();
    const seconds = Number(form.seconds);
    setBusy(true);
    setNote({ text: 'Starting the capture…' });
    let accepted = false;
    try {
      await apiJSON(base, 'POST', { token, namespace, machine: name, seconds, filter: form.filter.trim() || undefined, expiresAt: new Date(Date.now() + seconds * 1000).toISOString() });
      accepted = true;
      setNote({ text: `Capture started, ${seconds}s left.` });
      const result = await followCapture({
        token,
        seconds,
        list,
        stopped: () => gone.current,
        onTick: (c, left) => {
          if (c) setCaptures(c);
          setNote({ text: left > 0 ? `Capturing, ${left}s left.` : 'Waiting for the capture to finish…' });
        },
      });
      if (!gone.current) setNote(captureOutcome(result));
    } catch (e) {
      setNote({ text: `${accepted ? 'Capture started, but its state could not be read' : 'Capture was not started'}: ${apiErrorText(e)}`, failed: true });
    } finally {
      setBusy(false);
    }
  }

  function download(c: Capture) {
    downloadFile(`${base}/${encodeURIComponent(c.token)}`, `${c.token}.pcap`).catch((e) => {
      setNote({ text: `Download failed: ${apiErrorText(e)}`, failed: true });
      refresh();
    });
  }

  return (
    <Section title="Packet capture" help={`Record traffic on the VM's interface for up to ${MAX_CAPTURE_SECONDS} seconds, then download the .pcap for Wireshark. One capture runs per Machine at a time; FluxVM keeps only the most recent ones.`}>
      <div className="opform">
        <Field label="Seconds">
          <input type="number" min={1} max={MAX_CAPTURE_SECONDS} value={form.seconds} onChange={(e) => setForm({ ...form, seconds: e.target.value })} aria-invalid={!!secondsErr} />
        </Field>
        <Field label="Filter (BPF, optional)">
          <input value={form.filter} onChange={(e) => setForm({ ...form, filter: e.target.value })} placeholder="tcp port 443" aria-invalid={!!filterErr} />
        </Field>
      </div>
      {secondsErr && <p className="msg error" role="alert">{secondsErr}</p>}
      {filterErr && <p className="msg error" role="alert">{filterErr}</p>}
      <div className="rowactions left">
        <button disabled={busy || running || unavailable || !!secondsErr || !!filterErr} onClick={start}>Start capture</button>
        <button onClick={refresh}>Refresh list</button>
      </div>
      {running && !busy && <p className="help">A capture is running. Refresh the list to see when it ends.</p>}
      {note && <p className={note.failed ? 'msg error' : 'help'} role={note.failed ? 'alert' : 'status'}>{note.text}</p>}
      {listError && <p className="msg error" role="alert">{listError}</p>}
      {captures && captures.length === 0 && <p className="help">No captures yet.</p>}
      {captures && captures.length > 0 && <CaptureList captures={captures} onDownload={download} />}
    </Section>
  );
}
