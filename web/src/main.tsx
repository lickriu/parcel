import { useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { request, remove, upload, type Share, type Details, type Config } from './api';
import './style.css';

function bytes(n: number) {
  const index = Math.min(3, Math.floor(Math.log2(n) / 10));
  return Number((n / 1024 ** index).toFixed(1)) + ' ' + ['B', 'KB', 'MB', 'GB'][index];
}

function Delivery({ id, owner, reset }: { id: string; owner?: Share; reset: () => void }) {
  const [file, setFile] = useState<Details>();
  const [error, setError] = useState('');
  const [copied, setCopied] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const link = location.origin + '/f/' + id;
  const api = '/api/files/' + id;
  useEffect(() => {
    request<Details>(api)
      .then(setFile)
      .catch((e) => setError(e.message));
  }, [api]);
  function copy() {
    navigator.clipboard
      .writeText(link)
      .then(() => {
        setCopied(true);
        setTimeout(() => setCopied(false), 2000);
      })
      .catch(() => setError('Select and copy the link manually.'));
  }
  if (!file)
    return (
      <section aria-live="polite">
        {error ? (
          <>
            <h1>File unavailable</h1>
            <p>{error}</p>
            <a href="/">Send a file</a>
          </>
        ) : (
          <p>Opening file…</p>
        )}
      </section>
    );
  return (
    <section>
      <h1>{owner ? 'Link ready' : 'A file for you'}</h1>
      <p>
        {owner ? 'Anyone with this link can download the file.' : 'Download before the link expires.'}
      </p>
      <div className="receipt">
        {file.preview ? (
          <img className="preview" alt="Preview" src={api + '/preview'} />
        ) : (
          <img src="/parcel.svg" className="parcel" alt="" />
        )}
        <strong>{file.name}</strong>
        <span>
          {bytes(file.size)} · Expires{' '}
          {new Date(file.expires).toLocaleString(undefined, {
            month: 'short',
            day: 'numeric',
            hour: 'numeric',
            minute: '2-digit',
          })}
        </span>
      </div>
      {owner ? (
        <>
          <div className="link">
            <input
              readOnly
              aria-label="Share link"
              value={link}
              onClick={(e) => e.currentTarget.select()}
            />
            <button
              className="primary"
              onClick={() =>
                navigator.clipboard ? copy() : setError('Select and copy the link manually.')
              }
            >
              {copied ? 'Copied!' : 'Copy link'}
            </button>
          </div>
          {confirm ? (
            <div className="actions">
              <button onClick={() => setConfirm(false)}>Cancel</button>
              <button
                className="danger"
                onClick={() =>
                  remove(owner)
                    .then(reset)
                    .catch((e) => setError(e.message))
                }
              >
                Delete file now
              </button>
            </div>
          ) : (
            <div className="actions">
              <button onClick={reset}>Send another</button>
              <button onClick={() => setConfirm(true)}>Remove link</button>
            </div>
          )}
        </>
      ) : (
        <a className="primary" href={api + '/download'}>
          Download file <span aria-hidden="true">↓</span>
        </a>
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

function Sender({ config }: { config: Config }) {
  const [file, setFile] = useState<File>();
  const [hours, setHours] = useState(24);
  const [share, setShare] = useState<Share>();
  const [error, setError] = useState('');
  const [dragging, drag] = useState(false);
  const [sent, progress] = useState<number | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const controller = useRef<AbortController | null>(null);
  function choose(f?: File) {
    if (!f) return;
    const message = !f.size
      ? 'Choose a nonempty file.'
      : f.size > config.maxSize
        ? 'Choose a file under ' + bytes(config.maxSize) + '.'
        : '';
    setError(message);
    setFile(message ? undefined : f);
  }
  async function submit() {
    if (!file || sent !== null) return;
    const abort = new AbortController();
    controller.current = abort;
    progress(0);
    setError('');
    try {
      const result = await upload(file, hours, config.chunkSize, abort.signal, progress);
      setShare(result);
    } catch (e) {
      if (!abort.signal.aborted) setError(e instanceof Error ? e.message : 'Please try again.');
    } finally {
      progress(null);
      controller.current = null;
    }
  }
  if (share)
    return (
      <Delivery
        id={share.id}
        owner={share}
        reset={() => {
          setShare(undefined);
          setFile(undefined);
        }}
      />
    );
  return (
    <section>
      <h1>Send a file</h1>
      <p>Share a download link that expires on its own.</p>
      <input
        ref={picker}
        type="file"
        hidden
        onChange={(e) => {
          choose(e.target.files?.[0]);
          e.target.value = '';
        }}
      />
      <button
        className={'drop' + (dragging ? ' hover' : '')}
        disabled={sent !== null}
        type="button"
        onClick={() => picker.current?.click()}
        onDragOver={(e) => {
          e.preventDefault();
          drag(true);
        }}
        onDragLeave={() => drag(false)}
        onDrop={(e) => {
          e.preventDefault();
          drag(false);
          if (sent === null) choose(e.dataTransfer.files[0]);
        }}
      >
        <img className="parcel" src="/parcel.svg" alt="" />
        {file ? (
          <>
            <strong>{file.name}</strong>
            <span>
              {bytes(file.size)}
              {sent === null ? ' · Choose another' : ''}
            </span>
          </>
        ) : (
          <>
            <strong>
              Drop a file or <u>browse</u>
            </strong>
            <span>Up to {bytes(config.maxSize)}</span>
          </>
        )}
      </button>
      {sent === null ? (
        <>
          <div className="duration">
            <b>Link expires in</b>
            <div role="group" aria-label="Link lifetime">
              {[
                [1, '1 hour'],
                [24, '1 day'],
                [168, '7 days'],
              ].map(([value, label]) => (
                <button
                  key={value}
                  aria-pressed={hours === value}
                  onClick={() => setHours(Number(value))}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
          <button className="primary" disabled={!file} onClick={submit}>
            Create link <span aria-hidden="true">→</span>
          </button>
        </>
      ) : (
        file && (
          <div className="progress">
            <div className="actions">
              <b role="status">
                {sent === file.size
                  ? 'Finishing…'
                  : 'Uploading ' + Math.floor((sent / file.size) * 100) + '%'}
              </b>
              <button onClick={() => controller.current?.abort()}>Cancel</button>
            </div>
            <progress value={sent} max={file.size} />
          </div>
        )
      )}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

function App() {
  const [config, setConfig] = useState<Config>();
  const [failed, setFailed] = useState(false);
  const id = location.pathname.match(/^\/f\/([a-f0-9]{32})$/)?.[1];
  useEffect(() => {
    request<Config>('/api/config')
      .then(setConfig)
      .catch(() => setFailed(true));
  }, []);
  return (
    <main>
      <header>
        <a href="/">
          <img src="/box.svg" alt="" />
          Parcel
        </a>
        {config && <span className="status">{config.local ? 'Local storage' : 'Amazon S3'}</span>}
      </header>
      {failed ? (
        <section role="alert">
          Storage unavailable. <a href="">Try again</a>
        </section>
      ) : id ? (
        <Delivery id={id} reset={() => {}} />
      ) : config ? (
        <Sender config={config} />
      ) : (
        <p>Loading…</p>
      )}
      {config?.local && !id && <footer>Links work wherever this server is reachable.</footer>}
    </main>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
