import React, {useEffect, useState} from 'react';
import {api} from './api';
import {BenchmarkResults, runLabel} from './BenchmarkResults';
import {ModelSelect} from './ModelSelect';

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

const baseline = {prompt: baselinePrompt, requests: '12', concurrency: '1', maxTokens: '64', bypassCache: false};

export function Benchmarks({active, selection, onError}) {
  const models = selection.models.filter(({model}) => !model.openAIModel);
  const modelID = models.find(({model}) => model.id === selection.selected)?.model.id ?? models[0]?.model.id ?? '';
  const [runs, setRuns] = useState(null);
  const [historyUnavailable, setHistoryUnavailable] = useState(false);
  const [form, setForm] = useState(baseline);
  const [experiment, setExperiment] = useState('cache');
  const [selectedRun, setSelectedRun] = useState('');
  const [comparisonRun, setComparisonRun] = useState('');
  const [busy, setBusy] = useState(false);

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
      error => {
        if (!controller.signal.aborted) {
          setHistoryUnavailable(true);
          onError(error.message);
        }
      },
    );
    return () => controller.abort();
  }, [active, onError]);

  function field(name) {
    return {value: form[name], onChange: event => setForm({...form, [name]: event.target.value})};
  }

  async function run(event) {
    event.preventDefault();
    if (!selection.available || !modelID || busy || !promptValid) return;
    onError('');
    setBusy(true);
    try {
      const report = await api.benchmark({
        model: modelID,
        prompt: form.prompt,
        requests: Number(form.requests),
        concurrency: Number(form.concurrency),
        maxTokens: Number(form.maxTokens),
        bypassCache: canBypassCache && form.bypassCache,
      });
      setRuns(previous => [report, ...(previous ?? [])].slice(0, 30));
      if (current) setComparisonRun(current.id);
      setSelectedRun(report.id);
    } catch (error) {
      onError(error.message);
    } finally {
      setBusy(false);
    }
  }

  function reuse(report) {
    selection.onChange(report.model);
    setForm({
      prompt: report.prompt,
      requests: String(report.requests),
      concurrency: String(report.concurrency),
      maxTokens: String(report.maxTokens),
      bypassCache: report.bypassCache,
    });
    document.getElementById('benchmark-prompt').focus();
  }

  const current = runs?.find(run => run.id === selectedRun) ?? runs?.[0];
  const comparison = runs?.find(run => run.id === comparisonRun && run.id !== current?.id);
  const lesson = experiments[experiment];
  const selectedModel = models.find(({model}) => model.id === modelID);
  const canBypassCache = (selectedModel?.deploymentSpec?.runtime ?? selectedModel?.model.runtime) === 'llama-cpp';
  const promptBytes = new TextEncoder().encode(form.prompt).length;
  const promptValid = form.prompt.trim() !== '' && promptBytes <= 4000;

  return <div className="benchmark-page">
    <div className="grid">
      <section className="card">
        <h2>Run a benchmark</h2>
        <p>Measure streaming responses from the selected model. One warm-up finishes before measurement begins.</p>
        <form onSubmit={run}>
          <fieldset className="benchmark-fields" disabled={busy}>
            <ModelSelect {...selection} models={models} selected={modelID}/>
            <label>Prompt
              <textarea id="benchmark-prompt" {...field('prompt')} rows="4" required aria-describedby="benchmark-prompt-size"/>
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
            {canBypassCache && <label className="benchmark-checkbox">
              <input type="checkbox" checked={form.bypassCache}
                onChange={event => setForm({...form, bypassCache: event.target.checked})}/>
              Bypass prefix cache
            </label>}
          </fieldset>
          <button className="primary" disabled={!selection.available || !modelID || busy || !promptValid}>
            {busy ? 'Running benchmark…' : 'Run benchmark'}
          </button>
          {busy && <p className="hint" role="status">Warming up and measuring streams. This can take several minutes.</p>}
        </form>
      </section>
      <section className="card">
        <h2>Guided experiments</h2>
        <p>Run a baseline and a variant on the same model. Keep other inference traffic steady where possible.</p>
        <label>Experiment
          <select value={experiment} onChange={event => setExperiment(event.target.value)}>
            {Object.entries(experiments).map(([id, item]) => <option key={id} value={id}>{item.name}</option>)}
          </select>
        </label>
        <p>{lesson.instruction}{experiment === 'cache' && !canBypassCache && ' Select a ready llama.cpp model to run the cache-bypass variant.'}</p>
        <div className="benchmark-actions">
          <button disabled={busy} onClick={() => setForm(baseline)}>Load baseline</button>
          <button disabled={busy || (experiment === 'cache' && !canBypassCache)}
            onClick={() => setForm({...baseline, ...lesson.variant})}>Load variant</button>
        </div>
        <details className="model-details">
          <summary>How the workload runs</summary>
          <p>Each worker sends another request when its current stream finishes. This fixed-concurrency workload reveals how latency and throughput change as requests overlap. The model can stop before reaching the output cap.</p>
        </details>
      </section>
    </div>
    <section className="card">
      <h2>Run analysis</h2>
      {!runs && <p role="status">{historyUnavailable ? 'Benchmark history is unavailable.' : 'Loading benchmark history…'}</p>}
      {runs?.length === 0 && <p>Run a benchmark to see metrics and compare experiments here.</p>}
      {current && <>
        <div className="form-grid">
          <label>Run
            <select value={current.id} onChange={event => setSelectedRun(event.target.value)}>
              {runs.map(run => <option key={run.id} value={run.id}>{runLabel(run)}</option>)}
            </select>
          </label>
          <label>Compare with baseline
            <select value={comparison?.id ?? ''} onChange={event => setComparisonRun(event.target.value)}>
              <option value="">Choose a run</option>
              {runs.filter(run => run.id !== current.id).map(run =>
                <option key={run.id} value={run.id}>{runLabel(run)}</option>)}
            </select>
          </label>
        </div>
        <BenchmarkResults run={current} baseline={comparison}/>
        <button disabled={busy || !selection.available || !models.some(({model}) => model.id === current.model)}
          onClick={() => reuse(current)}>Reuse workload</button>
      </>}
    </section>
  </div>;
}
