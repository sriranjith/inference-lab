import React, {useEffect, useState} from 'react';
import {api} from './api';
import {ModelSelect} from './ModelSelect';

export function Benchmarks({active, selection, prompt, setPrompt, onError}) {
  const [runs, setRuns] = useState(null);
  const [requests, setRequests] = useState('5');
  const [concurrency, setConcurrency] = useState('1');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!active) return;
    let observe = true;
    api.benchmarks().then(
      data => { if (observe) setRuns(data); },
      error => { if (observe) onError(error.message); },
    );
    return () => { observe = false; };
  }, [active, onError]);

  async function run(event) {
    event.preventDefault();
    if (!selection.available || !selection.selected || busy) return;
    onError('');
    setBusy(true);
    try {
      await api.benchmark({
        model: selection.selected,
        requests: Number(requests),
        concurrency: Number(concurrency),
        maxTokens: 64,
        prompt,
      });
      setRuns(await api.benchmarks());
    } catch (error) {
      onError(error.message);
    } finally {
      setBusy(false);
    }
  }

  return <div className="grid">
    <section className="card">
      <h2>Run a benchmark</h2>
      <p>Runs against the model service inside the cluster, with one warm-up request.</p>
      <form onSubmit={run}>
        <ModelSelect {...selection}/>
        <label>Prompt
          <textarea value={prompt} onChange={event => setPrompt(event.target.value)} rows="4"/>
        </label>
        <div className="form-grid">
          <label>Requests (1–30)
            <input type="number" min="1" max="30" value={requests} onChange={event => setRequests(event.target.value)}/>
          </label>
          <label>Concurrency (1–4)
            <input type="number" min="1" max="4" value={concurrency} onChange={event => setConcurrency(event.target.value)}/>
          </label>
        </div>
        <p className="hint">Max 64 output tokens. Large runs may take several minutes.</p>
        <button className="primary" disabled={!selection.available || !selection.selected || busy}>
          {busy ? 'Running…' : 'Run benchmark'}
        </button>
      </form>
    </section>
    <section className="card">
      <h2>Recent runs</h2>
      <p>Compare runs with the same workload and environment. Percentiles vary with small samples.</p>
      {runs?.length === 0 && <div className="empty">No benchmark runs yet.</div>}
      {runs?.map(run => <div className="modelrow" key={run.id}>
        <div>
          <strong>{run.model}</strong>
          <div className="meta">{run.timestamp} · {run.requests} requests · concurrency {run.concurrency}</div>
          <div className="meta">
            p50 first content {run.p50TtftMs == null ? '—' : run.p50TtftMs.toFixed(0) + ' ms'}
            {' · '}p95 latency {run.p95LatencyMs == null ? '—' : run.p95LatencyMs.toFixed(0) + ' ms'}
          </div>
          <div className="meta">
            {run.requestsPerSecond.toFixed(2)} req/s · {run.errors} errors · output tokens/s {run.outputTokensPerSecond?.toFixed(1) ?? 'unavailable'}
          </div>
        </div>
      </div>)}
    </section>
  </div>;
}
