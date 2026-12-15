import React, {useEffect, useState} from 'react';
import {api} from '../../api/client';

const defaultPrompts = 'Explain Kubernetes reconciliation in simple terms.\nSummarize the benefits and trade-offs of caching.\nHow would you debug a slow API?';

function metric(report, key, stat) {
  const m = report?.benchmarks?.[0]?.metrics?.[key]?.successful;
  if (!m?.count) return '—';
  const v = stat === 'mean' ? m?.mean : m?.percentiles?.[stat];
  return Number.isFinite(v) ? v.toFixed(2) : '—';
}

export function GuideExperiments({selection, onError}) {
  const models = selection.models.filter(item => !item.model.openAIModel);
  const [selected, setSelected] = useState([]);
  const [prompts, setPrompts] = useState(defaultPrompts);
  const [requests, setRequests] = useState('10');
  const [concurrency, setConcurrency] = useState('1');
  const [maxTokens, setMaxTokens] = useState('64');
  const [route, setRoute] = useState('direct');
  const [jobs, setJobs] = useState([]);
  const [active, setActive] = useState('');
  const [reports, setReports] = useState({});
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let stopped = false;
    async function refresh() {
      try { const data = await api.guideExperiments(); if (!stopped) setJobs(data); }
      catch (e) { if (!stopped) onError(e.message); }
    }
    refresh(); const timer = setInterval(refresh, 5000);
    return () => { stopped = true; clearInterval(timer); };
  }, [onError]);
  const job = jobs.find(j => j.id === active) ?? jobs[0];
  useEffect(() => {
    if (!job) { setReports({}); return; }
    const controller = new AbortController();
    setReports({});
    const refresh = () => job.targets.forEach((_, i) => api.guideResult(job.id, i, controller.signal).then(
      data => setReports(previous => ({...previous, [i]: data})), () => {}));
    refresh();
    const timer = setInterval(refresh, 5000);
    return () => { clearInterval(timer); controller.abort(); };
  }, [job?.id, job?.status]);

  async function start(event) {
    event.preventDefault(); setBusy(true); onError('');
    try {
      const result = await api.createGuideExperiment({models:selected, prompts:prompts.split('\n').map(p => p.trim()).filter(Boolean), requests:Number(requests), concurrency:Number(concurrency), maxTokens:Number(maxTokens), route});
      setJobs(previous => [result, ...previous]); setActive(result.id);
    } catch (e) { onError(e.message); } finally { setBusy(false); }
  }
  async function remove() {
    if (!job) return;
    setBusy(true); try { await api.deleteGuideExperiment(job.id); setJobs(previous => previous.map(j => j.id === job.id ? {...j, status:'CANCELLED'} : j)); }
    catch (e) { onError(e.message); } finally { setBusy(false); }
  }
  function download(index) {
    const url = URL.createObjectURL(new Blob([JSON.stringify(reports[index], null, 2)], {type:'application/json'}));
    const a = document.createElement('a'); a.href = url; a.download = `${job.id}-${index}.json`; a.click(); URL.revokeObjectURL(url);
  }
  return <div className="benchmark-page">
    <section className="card">
      <h2>Compare models and runtimes</h2>
      <p>GuideLLM benchmarks selected ready deployments one at a time with the same workload. The job continues when you leave this page.</p>
      <form onSubmit={start}>
        <fieldset disabled={busy}>
          <legend>Ready deployments</legend>
          <label>Measurement path<select value={route} onChange={e=>setRoute(e.target.value)}><option value="direct">Direct to runtime</option><option value="gateway">Through gateway</option></select></label>
          {route === 'gateway' && <p className="hint">Requires the inference-gateway-benchmark Secret with an api-key authorized for each selected model. Local proxy overhead is included.</p>}
          {models.length === 0 && <p>No cluster-hosted models are ready. Deploy a model in Admin first.</p>}
          {models.map(({model, deploymentSpec}) => <label className="benchmark-checkbox" key={model.id}>
            <input type="checkbox" checked={selected.includes(model.id)} onChange={e => setSelected(e.target.checked ? [...selected, model.id] : selected.filter(id => id !== model.id))}/>
            {model.name} · {model.id} · {deploymentSpec?.runtime || model.runtime} · {model.quantization}
          </label>)}
          <label>Prompts, one per line<textarea value={prompts} rows="5" onChange={e => setPrompts(e.target.value)} required/></label>
          <div className="benchmark-numbers">
            <label>Requests per model<input type="number" min="1" max="1000" value={requests} onChange={e => setRequests(e.target.value)} required/></label>
            <label>Concurrent requests<input type="number" min="1" max="16" value={concurrency} onChange={e => setConcurrency(e.target.value)} required/></label>
            <label>Output token target<input type="number" min="1" max="512" value={maxTokens} onChange={e => setMaxTokens(e.target.value)} required/></label>
          </div>
        </fieldset>
        <button className="primary" disabled={busy || selected.length === 0 || selected.length > 6}>Start comparison</button>
        <p className="hint">Select up to six ready deployments. Prompts and responses may be saved in the reports; use nonsensitive data.</p>
      </form>
    </section>
    <section className="card">
      <h2>Comparison results</h2>
      {jobs.length === 0 ? <p>No GuideLLM experiments yet.</p> : <>
        <label>Experiment<select value={job?.id || ''} onChange={e => setActive(e.target.value)}>{jobs.map(j => <option key={j.id} value={j.id}>{j.created} · {j.status} · {j.id}</option>)}</select></label>
        <p role="status">{job.status}{job.message ? ': ' + job.message : ''} · Path: {job.workload?.route || 'direct'}</p>
        <div className="benchmark-table" role="region" aria-label="Model comparison" tabIndex="0"><table>
          <thead><tr><th>Model</th><th>Runtime</th><th>Precision</th><th>Completed / errored</th><th>Requests/s mean</th><th>Output tokens/s mean</th><th>TTFT p95 (ms)</th><th>Request latency p95 (s)</th><th>Report</th></tr></thead>
          <tbody>{job.targets.map((target, i) => <tr key={i}>
            <td>{target.model.name}</td><td>{target.deployment?.runtime || target.model.runtime}</td><td>{target.model.quantization}</td>
            <td>{reports[i] ? `${reports[i]?.benchmarks?.[0]?.metrics?.request_latency?.successful?.count ?? '—'} / ${reports[i]?.benchmarks?.[0]?.metrics?.request_latency?.errored?.count ?? '—'}` : '—'}</td>
            <td>{metric(reports[i], 'requests_per_second', 'mean')}</td><td>{metric(reports[i], 'output_tokens_per_second', 'mean')}</td><td>{metric(reports[i], 'time_to_first_token_ms', 'p95')}</td><td>{metric(reports[i], 'request_latency', 'p95')}</td>
            <td>{reports[i] ? <button onClick={() => download(i)}>Download JSON</button> : 'Pending'}</td>
          </tr>)}</tbody>
        </table></div>
        <p className="hint">Missing metrics are shown as a dash. Results compare whole configurations: model revision, precision, hardware and runtime may differ. Reports capture the requested deployment and artifact details.</p>
        <details><summary>Workload and deployment details</summary><pre>{JSON.stringify({workload:job.workload, targets:job.targets}, null, 2)}</pre></details>
        {(job.status === 'RUNNING' || job.status === 'PENDING') && <button disabled={busy} onClick={remove}>Cancel experiment</button>}
      </>}
    </section>
  </div>;
}
