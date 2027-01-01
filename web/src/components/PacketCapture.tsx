// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useRef, useState } from 'react';
import { api, apiErrorText, apiJSON, downloadFile, isViewer } from '../api';
import { ApiError } from '../lib/errors';
import { Capture, captureList, captureOutcome, captureSummary, captureSupport, CaptureSupport, captureToken, downloadBlocked, filterError, followCapture, MAX_CAPTURE_SECONDS, secondsError } from '../lib/capture';
import { Field } from './JsonTerminal';
import { Section } from './Tabs';

// How long to ask FluxVM to keep the file; it never keeps one longer.
const CAPTURE_KEEP_MS = 15 * 60_000;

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
          {!isViewer() && (
            <button className="sm" disabled={!!downloadBlocked(c)} title={downloadBlocked(c)} onClick={() => onDownload(c)}>
              Download .pcap
            </button>
          )}
        </li>
      ))}
    </ul>
  );
}

// The Packet capture tab of a Machine's page. Whether a Machine can be captured at all is
// FluxVM's call: its support report disables the start, and without one its
// refusal is what gets shown.
export default function PacketCapture({ namespace, name }: { namespace: string; name: string }) {
  const base = `/api/v1/machines/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/network-capture`;
  const [form, setForm] = useState({ seconds: String(MAX_CAPTURE_SECONDS), filter: '' });
  const [captures, setCaptures] = useState<Capture[]>();
  const [note, setNote] = useState<Note>();
  const [listError, setListError] = useState('');
  // The list is refused outright (no runtime, not allowed, relay off): a start would be too.
  const [unavailable, setUnavailable] = useState(false);
  const [busy, setBusy] = useState(false);
  const [support, setSupport] = useState<CaptureSupport>();
  const gone = useRef(false);

  const list = async () => {
    const answer = await api<Capture[] | { items?: Capture[] }>(base);
    setSupport(captureSupport(answer));
    return captureList(answer);
  };
  const refresh = () =>
    list()
      .then((c) => (setCaptures(c), setListError(''), setUnavailable(false)))
      .catch((e) => {
        setListError(`Captures could not be listed: ${apiErrorText(e)}`);
        setSupport(undefined);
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
  const unsupported = support?.supported === false;
  // Supported, but this node cannot apply a filter.
  const noFilter = !!support?.supported && support.filter === false;
  const filter = noFilter ? '' : form.filter;
  const filterErr = filterError(filter);
  const running = !!captures?.some((c) => c.state === 'running');

  async function start() {
    const token = captureToken();
    const seconds = Number(form.seconds);
    setBusy(true);
    setNote({ text: 'Starting the capture…' });
    let accepted = false;
    try {
      await apiJSON(base, 'POST', { token, namespace, machine: name, seconds, filter: filter.trim() || undefined, expiresAt: new Date(Date.now() + CAPTURE_KEEP_MS).toISOString() });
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
      {!isViewer() && <div className="opform">
        <Field label="Seconds">
          <input type="number" min={1} max={MAX_CAPTURE_SECONDS} value={form.seconds} onChange={(e) => setForm({ ...form, seconds: e.target.value })} aria-invalid={!!secondsErr} />
        </Field>
        <Field label="Filter (BPF, optional)">
          <input value={filter} disabled={noFilter} onChange={(e) => setForm({ ...form, filter: e.target.value })} placeholder={noFilter ? 'not available for this Machine' : 'tcp port 443'} aria-invalid={!!filterErr} />
        </Field>
      </div>}
      {secondsErr && <p className="msg error" role="alert">{secondsErr}</p>}
      {filterErr && <p className="msg error" role="alert">{filterErr}</p>}
      <div className="rowactions left">
        {!isViewer() && <button disabled={busy || running || unavailable || unsupported || !!secondsErr || !!filterErr} onClick={start}>Start capture</button>}
        <button onClick={refresh}>Refresh list</button>
      </div>
      {unsupported && <p className="help">Capture is not available: {support?.reason || 'FluxVM gave no reason'}</p>}
      {running && !busy && <p className="help">A capture is running. Refresh the list to see when it ends.</p>}
      {note && <p className={note.failed ? 'msg error' : 'help'} role={note.failed ? 'alert' : 'status'}>{note.text}</p>}
      {listError && <p className="msg error" role="alert">{listError}</p>}
      {captures && captures.length === 0 && <p className="help">No captures yet.</p>}
      {captures && captures.length > 0 && <CaptureList captures={captures} onDownload={download} />}
    </Section>
  );
}
