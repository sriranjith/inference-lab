import React, {useEffect, useRef, useState} from 'react';
import {api} from '../../api/client';
import {BenchmarkResults, runLabel, runName} from './BenchmarkResults';
import {ModelSelect} from '../../components/ModelSelect';

const baselinePrompt = 'Write a detailed, numbered guide for setting up a vegetable garden. Explain each step and continue until the guide is complete.';
const context = [
  'The garden is in a warm coastal city. Summer afternoons are hot and humid, and rainfall is concentrated in a few months.',
  'The growing area is a small terrace with six hours of morning sun. The caretaker can visit daily to check soil moisture.',
  'Available materials include compost, mulch, coco coir, seed trays, buckets, a watering can, and stakes made from bamboo.',
  'Seeds include tomatoes, okra, beans, coriander and spinach. Some planters have existing herbs that should stay in place.',
  'The caretaker is new to gardening, uses a limited budget and would like to harvest leafy greens while slower crops mature.',
].join(' ');

const experiments = {
  cache: {
    name: 'Prefix caching',
    instruction: 'Load the baseline to let llama.cpp reuse the prompt prefix. Load the variant to bypass the cache with the same prompt. Compare cached tokens, prefill and TTFT.',
    variant: {bypassCache: true},
  },
  concurrency: {
    name: 'Concurrency and throughput',
    instruction: 'Run at concurrency 1, then 4. Look for higher aggregate throughput alongside slower first content or higher tail latency.',
    variant: {concurrency: '4'},
  },
  prefill: {
    name: 'Prompt length and prefill',
    instruction: 'Compare a short prompt with the same task plus background context. Check input token counts and first-content latency. Repeated prompts and the warm-up can benefit from prefix caching.',
    variant: {prompt: 'Background for the guide:\n' + context + '\n\n' + baselinePrompt},
  },
  decode: {
    name: 'Output length and decode',
    instruction: 'Raise the output cap from 64 to 128. Verify that actual output tokens increased before attributing a change in end-to-end latency to generation length.',
    variant: {maxTokens: '128'},
  },
};

const baseline = {prompt: baselinePrompt, requests: '12', concurrency: '1', maxTokens: '64', bypassCache: false, ttftSloMs: '', tpotSloMs: ''};

export function Benchmarks({active, selection, section = 'run'}) {
  const models = selection.models.filter(({model}) => !model.openAIModel);
  const modelID = models.find(({model}) => model.id === selection.selected)?.model.id ?? models[0]?.model.id ?? '';
  const [runs, setRuns] = useState(null);
  const [historyUnavailable, setHistoryUnavailable] = useState(false);
  const [historyAttempt, setHistoryAttempt] = useState(0);
  const [form, setForm] = useState(baseline);
  const [experiment, setExperiment] = useState('cache');
  const [selectedRun, setSelectedRun] = useState('');
  const [historyQuery, setHistoryQuery] = useState('');
  const [historyPath, setHistoryPath] = useState('');
  const [comparisonRun, setComparisonRun] = useState('');
  const [busy, setBusy] = useState(false);
  const [experimentRun, setExperimentRun] = useState('');
  const [progress, setProgress] = useState('');
  const [route, setRoute] = useState('gateway');
  const [gatewayKey, setGatewayKey] = useState('');
  const [error, setError] = useState('');
  const [completedRun, setCompletedRun] = useState(null);
  const abortRef = useRef(null);
  const focusPrompt = useRef(false);
  const promptRef = useRef(null);

  useEffect(() => () => abortRef.current?.abort(), []);

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    setHistoryUnavailable(false);
    api.benchmarks(controller.signal).then(
      data => {
        if (!controller.signal.aborted) {
          setRuns(previous => {
            const knownRuns = new Map(data.map(run => [run.id, run]));
            for (const run of previous ?? []) knownRuns.set(run.id, run);
            return [...knownRuns.values()].sort((a, b) => b.id.localeCompare(a.id)).slice(0, 30);
          });
        }
      },
      () => {
        if (!controller.signal.aborted) {
          setHistoryUnavailable(true);
        }
      },
    );
    return () => controller.abort();
  }, [active, historyAttempt]);

  useEffect(() => {
    if (active && section === 'run' && focusPrompt.current) {
      promptRef.current?.focus();
      focusPrompt.current = false;
    }
  }, [active, section]);

  function field(name) {
    return {value: form[name], onChange: event => setForm({...form, [name]: event.target.value})};
  }

  async function run(event) {
    event.preventDefault();
    if (!selection.available || !modelID || busy || !promptValid || !sloValid || needsKey) return;
    setError('');
    setCompletedRun(null);
    setBusy(true);
    try {
      const report = await api.benchmark({
        model: modelID,
        prompt: form.prompt,
        requests: Number(form.requests),
        concurrency: Number(form.concurrency),
        maxTokens: Number(form.maxTokens),
        bypassCache: canBypassCache && form.bypassCache,
        route, gatewayKey: route === 'gateway' ? gatewayKey.trim() : '',
        ttftSloMs: Number(form.ttftSloMs), tpotSloMs: Number(form.tpotSloMs),
      });
      setRuns(previous => [report, ...(previous ?? [])].slice(0, 30));
      if (current) setComparisonRun(current.id);
      setSelectedRun(report.id);
      setCompletedRun(report);
    } catch (error) {
      setError(error.message);
    } finally {
      setBusy(false);
    }
  }

  async function runExperiment() {
    if (!selection.available || !modelID || busy || !promptValid || !sloValid || needsKey || (experiment === 'cache' && !canBypassCache)) return;
    const id = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`;
    const base = {model: modelID, prompt: form.prompt, requests: Number(form.requests), concurrency: Number(form.concurrency), maxTokens: Number(form.maxTokens), bypassCache: canBypassCache && form.bypassCache, ttftSloMs: Number(form.ttftSloMs), tpotSloMs: Number(form.tpotSloMs), experimentId: id, experimentName: lesson.name, route, gatewayKey: route === 'gateway' ? gatewayKey.trim() : ''};
    const variants = experiment === 'concurrency' ? [1, 2, 4].map(concurrency => ({...base, concurrency})) :
      experiment === 'cache' ? [{...base, bypassCache: false}, {...base, bypassCache: true}] :
      experiment === 'decode' ? [{...base, maxTokens: 64}, {...base, maxTokens: 128}] :
      [{...base, prompt: baselinePrompt}, {...base, prompt: 'Background for the guide:\n' + context + '\n\n' + baselinePrompt}];
    const controller = new AbortController();
    abortRef.current = controller;
    setExperimentRun(id);
    setBusy(true);
    setError('');
    let first = '';
    try {
      for (let i = 0; i < variants.length; i++) {
        setProgress(`Running ${i + 1} of ${variants.length}. Each run includes a warm-up.`);
        const report = await api.benchmark(variants[i], controller.signal);
        setRuns(previous => [report, ...(previous ?? [])].slice(0, 30));
        if (!first) first = report.id;
        else setComparisonRun(first);
        setSelectedRun(report.id);
      }
      setProgress('Experiment complete.');
    } catch (error) {
      if (error.name === 'AbortError') setProgress('Experiment cancelled. Completed runs remain in history.');
      else { setProgress('Experiment stopped. Completed runs remain in history.'); setError(error.message); }
    } finally {
      abortRef.current = null;
      setBusy(false);
    }
  }

  function reuse(report) {
    selection.onChange(report.model);
    setRoute(report.route === 'gateway' ? 'gateway' : 'direct');
    setError('');
    setCompletedRun(null);
    setForm({
      prompt: report.prompt,
      requests: String(report.requests),
      concurrency: String(report.concurrency),
      maxTokens: String(report.maxTokens),
      bypassCache: report.bypassCache,
      ttftSloMs: report.ttftSloMs ? String(report.ttftSloMs) : '',
      tpotSloMs: report.tpotSloMs ? String(report.tpotSloMs) : '',
    });
    focusPrompt.current = true;
    window.location.hash = 'benchmarks/run';
  }

  const current = runs?.find(run => run.id === selectedRun) ?? runs?.[0];
  const showingRun = current && current.id === selectedRun;
  const visibleRuns = runs?.filter(run => {
    const path = run.route === 'gateway' ? 'gateway' : 'direct';
    return (!historyPath || historyPath === path) && runLabel(run).toLowerCase().includes(historyQuery.trim().toLowerCase());
  });
  const comparison = runs?.find(run => run.id === comparisonRun && run.id !== current?.id);
  const lesson = experiments[experiment];
  const selectedModel = models.find(({model}) => model.id === modelID);
  const canBypassCache = (selectedModel?.deploymentSpec?.runtime ?? selectedModel?.model.runtime) === 'llama-cpp';
  const promptBytes = new TextEncoder().encode(form.prompt).length;
  const promptValid = form.prompt.trim() !== '' && promptBytes <= 4000;
  const sloValid = (!form.ttftSloMs && !form.tpotSloMs) || (Number(form.ttftSloMs) > 0 && Number(form.tpotSloMs) > 0);
  const needsKey = route === 'gateway' && !gatewayKey.trim();
  const routeFields = <>
    <label>Measurement path<select value={route} onChange={e => setRoute(e.target.value)}><option value="direct">Direct to runtime</option><option value="gateway">Through gateway</option></select></label>
    {route === 'gateway' && <label>Gateway client key<input type="password" autoComplete="off" value={gatewayKey} onChange={e => setGatewayKey(e.target.value)} required/></label>}
    <p className="hint">{route === 'gateway' ? 'Includes gateway policy and forwarding. The key is not saved in results.' : 'Measures the model endpoint directly; intended for local administrators.'}</p>
  </>;
  const groups = [...new Map((runs ?? []).filter(run => run.experimentId).map(run => [run.experimentId, run.experimentName])).entries()];
  const groupRuns = (runs ?? []).filter(run => run.experimentId === experimentRun).sort((a, b) => a.id.localeCompare(b.id));

  function exportExperiment() {
    const blob = new Blob([JSON.stringify({name: groupRuns[0]?.experimentName, runs: groupRuns}, null, 2)], {type: 'application/json'});
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `inference-experiment-${experimentRun}.json`;
    link.click();
    URL.revokeObjectURL(url);
  }

  return <div className="benchmark-page">
    {section === 'run' && <section className="card benchmark-setup">
        <h2>Run a benchmark</h2>
        <p>Measure streaming responses from the selected model. One warm-up finishes before measurement begins.</p>
        <form onSubmit={run}>
          <fieldset className="benchmark-fields" disabled={busy}>
            <div className="form-grid benchmark-target">
              <ModelSelect {...selection} models={models} selected={modelID}/>
              {routeFields}
            </div>
            <label>Prompt
              <textarea id="benchmark-prompt" ref={promptRef} {...field('prompt')} rows="4" required aria-describedby="benchmark-prompt-size"/>
            </label>
            <p id="benchmark-prompt-size" className={promptBytes > 4000 ? 'benchmark-warning' : 'hint'}>
              {promptBytes.toLocaleString()} / 4,000 bytes. The prompt is saved with the run.
            </p>
            <div className="benchmark-numbers">
              <label>Requests
                <input type="number" min="1" max="30" required {...field('requests')}/>
              </label>
              <label>Concurrency
                <input type="number" min="1" max="4" required {...field('concurrency')}/>
              </label>
              <label>Max output tokens
                <input type="number" min="1" max="256" required {...field('maxTokens')}/>
              </label>
            </div>
            <details className="model-details"><summary>Goodput SLOs (optional)</summary>
              <p className="hint">Set both limits to measure the rate of requests meeting them.</p>
              <div className="benchmark-numbers">
                <label>TTFT limit (ms)<input type="number" min="0.01" step="any" {...field('ttftSloMs')}/></label>
                <label>TPOT limit (ms)<input type="number" min="0.01" step="any" {...field('tpotSloMs')}/></label>
              </div>
            </details>
            {!sloValid && <p className="benchmark-warning">Enter both positive SLO limits or leave both empty.</p>}
            {canBypassCache && <label className="benchmark-checkbox">
              <input type="checkbox" checked={form.bypassCache}
                onChange={event => setForm({...form, bypassCache: event.target.checked})}/>
              Bypass prefix cache
            </label>}
          </fieldset>
          {error && <p className="error" role="alert">{error}</p>}
          <button className="primary" disabled={!selection.available || !modelID || busy || !promptValid || !sloValid || needsKey}>
            {busy && !abortRef.current ? 'Running benchmark…' : 'Run benchmark'}
          </button>
          {busy && <p className="hint" role="status">{abortRef.current
            ? 'A guided experiment is running.'
            : 'Warming up and measuring streams. This can take several minutes.'}</p>}
          {completedRun && <p className="run-complete" role="status">
            {runName(completedRun)} finished with {completedRun.successes} of {completedRun.requests} requests successful.{' '}
            <a href="#benchmarks/history" onClick={() => setSelectedRun(completedRun.id)}>View results</a>
          </p>}
        </form>
      </section>}
    {section === 'experiments' && <section className="card benchmark-setup">
        <h2>Guided experiments</h2>
        <p>Run a baseline and a variant on the same model. Keep other inference traffic steady where possible.</p>
        <ModelSelect {...selection} models={models} selected={modelID}/>
        {routeFields}
        <label>Experiment
          <select value={experiment} onChange={event => setExperiment(event.target.value)}>
            {Object.entries(experiments).map(([id, item]) => <option key={id} value={id}>{item.name}</option>)}
          </select>
        </label>
        <p>{lesson.instruction}{experiment === 'cache' && !canBypassCache && ' Select a ready llama.cpp model to run the cache-bypass variant.'}</p>
        <details className="model-details"><summary>Goodput SLOs (optional)</summary>
          <p className="hint">Set both limits to measure the rate of requests meeting them.</p>
          <div className="benchmark-numbers">
            <label>TTFT limit (ms)<input type="number" min="0.01" step="any" {...field('ttftSloMs')} disabled={busy}/></label>
            <label>TPOT limit (ms)<input type="number" min="0.01" step="any" {...field('tpotSloMs')} disabled={busy}/></label>
          </div>
          {!sloValid && <p className="benchmark-warning">Enter both positive SLO limits or leave both empty.</p>}
        </details>
        <div className="benchmark-actions">
          <button disabled={busy} onClick={() => setForm(current => ({...baseline, ttftSloMs: current.ttftSloMs, tpotSloMs: current.tpotSloMs}))}>Load baseline</button>
          <button disabled={busy || (experiment === 'cache' && !canBypassCache)}
            onClick={() => setForm(current => ({...baseline, ...lesson.variant, ttftSloMs: current.ttftSloMs, tpotSloMs: current.tpotSloMs}))}>Load variant</button>
        </div>
        <div className="benchmark-actions">
          <button className="primary" disabled={busy || !selection.available || !modelID || !promptValid || !sloValid || needsKey || (experiment === 'cache' && !canBypassCache)} onClick={runExperiment}>Run experiment</button>
          {busy && abortRef.current && <button onClick={() => abortRef.current?.abort()}>Cancel experiment</button>}
        </div>
        {progress && <p role="status">{progress}</p>}
        {error && <p className="error" role="alert">{error}</p>}
        <p className="hint">Runs execute sequentially. Concurrency uses 1, 2 and 4; prompt and output experiments use the supplied preset values. Completed runs are saved individually. Keep this page open while running.</p>
        <details className="model-details">
          <summary>How the workload runs</summary>
          <p>Each worker sends another request when its current stream finishes. This fixed-concurrency workload reveals how latency and throughput change as requests overlap. The model can stop before reaching the output cap.</p>
        </details>
      </section>}
    {section === 'experiments' && <section className="card">
      <h2>Experiment results</h2>
      <p>Compare completed runs from an experiment. History shows the latest 30 benchmark runs; export results to keep a copy.</p>
      <label>Experiment
        <select value={experimentRun} onChange={event => setExperimentRun(event.target.value)}>
          <option value="">Choose an experiment</option>
          {groups.map(([id, name]) => <option key={id} value={id}>{name} · {id}</option>)}
        </select>
      </label>
      {groupRuns.length > 0 && <>
        <div className="benchmark-table" role="region" aria-label="Experiment comparison" tabIndex="0">
          <table><thead><tr><th>Run</th><th>Concurrency</th><th>Prompt bytes</th><th>Output cap</th><th>Cache</th><th>Successes</th><th>p95 first content</th><th>p95 latency</th><th>Requests/s</th><th>Output tokens/s</th></tr></thead>
            <tbody>{groupRuns.map(run => <tr key={run.id}>
              <td><a href="#benchmarks/history" onClick={() => setSelectedRun(run.id)}>{runName(run)}</a></td><td>{run.concurrency}</td><td>{new TextEncoder().encode(run.prompt).length}</td><td>{run.maxTokens}</td><td>{run.bypassCache ? 'Bypassed' : 'Default'}</td><td>{run.successes}/{run.requests}</td>
              {[run.p95TtftMs, run.p95LatencyMs, run.requestsPerSecond, run.outputTokensPerSecond].map((v, i) => <td key={i}>{Number.isFinite(v) ? v.toFixed(2) : '—'}{i < 2 && Number.isFinite(v) ? ' ms' : ''}</td>)}
            </tr>)}</tbody></table>
        </div>
        <p className="hint">p95 estimates are sensitive to slow requests with fewer than 20 successful samples. Runs may differ in deployment or artifact settings; inspect individual runs before drawing conclusions.</p>
        <button onClick={exportExperiment}>Export experiment JSON</button>
      </>}
    </section>}
    {section === 'history' && <section className="card">
      <div className="section-heading history-heading">
        <h2>{showingRun ? runName(current) : 'Run history'}</h2>
        <div className="history-actions">{showingRun ? <>
          <button onClick={() => setSelectedRun('')}>Back to history</button>
          <button disabled={busy || !selection.available || !models.some(({model}) => model.id === current.model)}
            onClick={() => reuse(current)}>Reuse workload</button>
        </> : <a className="primary history-launch" href="#benchmarks/run">Run a benchmark</a>}</div>
      </div>
      {historyUnavailable && <div className="error" role="status">
        <p>{runs ? 'Couldn’t refresh history. Showing previously loaded runs.' : 'Couldn’t load benchmark history.'}</p>
        <button className="retry-button" onClick={() => setHistoryAttempt(attempt => attempt + 1)}>Retry</button>
      </div>}
      {!runs && !historyUnavailable && <p role="status">Loading benchmark history…</p>}
      {runs?.length === 0 && <p>No saved runs yet.</p>}
      {!showingRun && runs?.length > 0 && <>
        <div className="form-grid run-index-filters">
          <label>Search runs<input type="search" value={historyQuery} onChange={event => setHistoryQuery(event.target.value)} placeholder="Run name or model"/></label>
          <label>Measurement path<select value={historyPath} onChange={event => setHistoryPath(event.target.value)}>
            <option value="">All paths</option><option value="gateway">Gateway</option><option value="direct">Direct</option>
          </select></label>
        </div>
        {visibleRuns.length ? <div className="benchmark-table run-index" role="region" aria-label="Saved benchmark runs" tabIndex="0"><table>
          <thead><tr><th scope="col">Run</th><th scope="col">Path</th><th scope="col">Concurrency</th><th scope="col">Completed requests</th><th scope="col">Started</th></tr></thead>
          <tbody>{visibleRuns.map(run => <tr key={run.id}>
            <th scope="row"><button className="run-index-name" onClick={() => setSelectedRun(run.id)}>{runName(run)}</button><span className="meta">{run.model}</span></th>
            <td>{run.route === 'gateway' ? 'Gateway' : 'Direct'}</td><td>{run.concurrency}</td><td>{run.successes} / {run.requests}</td>
            <td>{new Date(run.timestamp).toLocaleString()}</td>
          </tr>)}</tbody>
        </table></div> : <p role="status">No runs match your filters.</p>}
      </>}
      {showingRun && <>
        <div className="form-grid">
          <label>Compare with baseline
            <select value={comparison?.id ?? ''} onChange={event => setComparisonRun(event.target.value)}>
              <option value="">Choose a run</option>
              {runs.filter(run => run.id !== current.id).map(run =>
                <option key={run.id} value={run.id}>{runLabel(run)}</option>)}
            </select>
          </label>
        </div>
        <BenchmarkResults run={current} baseline={comparison}/>
      </>}
    </section>}
  </div>;
}
