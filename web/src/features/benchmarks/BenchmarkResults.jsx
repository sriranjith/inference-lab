import React, {useState} from 'react';

const resultViews = {
  overview: 'Overview',
  metrics: 'Metrics',
  requests: 'Requests',
  workload: 'Workload',
};

const percentiles = ['50', '90', '95', '99'];
const metrics = [
  {title: 'Latency', rows: [
    ...[['ttftMs', 'TTFT'], ['tpotMs', 'TPOT / average ITL'], ['latencyMs', 'End-to-end latency']].flatMap(([field, label]) => percentiles.map(p => ({
      key: field + p, label: `${label} (p${p})`, unit: 'ms',
      detail: field === 'ttftMs' ? 'First visible content, which may contain multiple tokens.' : field === 'tpotMs' ? 'Percentile across per-request averages; not per-token ITL percentiles.' : 'Through the stream completion marker.',
      calculate: run => percentile(run, field, Number(p)),
    }))),
    {key: 'queue', label: 'Scheduler queueing delay', detail: 'Not reported by the benchmark stream.'},
    {key: 'p50PrefillMs', label: 'Engine prefill (p50)', unit: 'ms'},
    {key: 'p50DecodeMs', label: 'Engine decode (p50)', unit: 'ms'},
  ]},
  {title: 'Additional latency', rows: [
    {key: 'queue', label: 'Scheduler queueing delay', detail: 'Not reported by the benchmark stream.'},
    {key: 'p50PrefillMs', label: 'Engine prefill (p50)', unit: 'ms'},
    {key: 'p50DecodeMs', label: 'Engine decode (p50)', unit: 'ms'},
  ]},
  {title: 'Throughput', rows: [
    {key: 'outputTokensPerSecond', label: 'System output throughput', unit: 'tok/s', detail: 'Successful output tokens divided by measured run duration.'},
    {key: 'perUser', label: 'Per-request output throughput (mean)', unit: 'tok/s', detail: 'Mean of 1,000 / TPOT in milliseconds for requests with measurable TPOT.', calculate: run => mean(successful(run).map(sample => sample.tpotMs > 0 ? 1000 / sample.tpotMs : null))},
    {key: 'totalTps', label: 'Total input + output throughput', unit: 'tok/s', detail: 'Successful input and output tokens divided by measured duration. Requires complete usage.', calculate: totalThroughput},
    {key: 'requestsPerSecond', label: 'Request throughput', unit: 'req/s', detail: 'Successful requests per measured second, including time spent on failures.'},
  ]},
  {title: 'Efficiency and hardware', rows: [
    {key: 'goodput', label: 'Goodput at this concurrency', unit: 'req/s', detail: 'Successful requests meeting both per-request SLOs per measured second. This is not the maximum across concurrency levels.', calculate: goodput},
    {key: 'cacheHitPercent', label: 'Prefix cache hit rate', unit: '%', deltaUnit: 'pp', detail: 'Cached tokens divided by input tokens for requests with paired cache data.'},
    {key: 'kvUtil', label: 'KV cache utilization', detail: 'GPU KV block utilization is not collected.'},
    {key: 'mfu', label: 'Model FLOPs utilization (MFU)', detail: 'FLOPs and theoretical device peak are not collected.'},
    {key: 'mbu', label: 'Memory bandwidth utilization (MBU)', detail: 'Device bandwidth and peak HBM bandwidth are not collected.'},
    {key: 'vram', label: 'Peak VRAM usage', detail: 'GPU memory telemetry is not collected.'},
  ]},
  {title: 'Cost and reliability', rows: [
    {key: 'cost', label: 'Cost per 1M tokens', detail: 'Infrastructure pricing is not configured.'},
    {key: 'power', label: 'Tokens per watt', detail: 'Power or energy telemetry is not collected.'},
    {key: 'errorRate', label: 'Error rate', unit: '%', detail: 'All failed measured requests, including known timeouts.', calculate: run => run.samples?.length ? 100 * run.samples.filter(s => s.error).length / run.samples.length : null},
    {key: 'timeoutRate', label: 'Timeout rate', unit: '%', detail: 'Known timeouts divided by measured requests. Older runs may not classify errors.', calculate: timeoutRate},
    {key: 'dropped', label: 'Dropped request rate', detail: 'Dropped requests cannot be distinguished reliably from other failures.'},
  ]},
  {title: 'Tokens and prefix cache', rows: [
    {key: 'inputTokens', label: 'Input tokens / request', count: true},
    {key: 'outputTokens', label: 'Output tokens / request', count: true},
    {key: 'cachedTokens', label: 'Cached input tokens / request', count: true},
    {key: 'uncachedTokens', label: 'Uncached input tokens / request', count: true},
  ]},
];

function successful(run) { return (run?.samples || []).filter(s => !s.error); }
function mean(values) {
  const valid = values.filter(Number.isFinite);
  return valid.length ? valid.reduce((a, b) => a + b, 0) / valid.length : null;
}
function percentile(run, field, p) {
  const values = successful(run).map(s => s[field]).filter(Number.isFinite).sort((a, b) => a - b);
  return values.length ? values[Math.ceil(values.length * p / 100) - 1] : null;
}
function totalThroughput(run) {
  if (!run?.successes || !(run.durationSeconds > 0) || run.inputTokens?.samples !== run.successes || run.outputTokens?.samples !== run.successes) return null;
  return (run.inputTokens.total + run.outputTokens.total) / run.durationSeconds;
}
function goodput(run) {
  if (!(run?.ttftSloMs > 0 && run?.tpotSloMs > 0 && run.durationSeconds > 0)) return null;
  const samples = successful(run);
  if (samples.some(s => !Number.isFinite(s.tpotMs) || !Number.isFinite(s.ttftMs))) return null;
  return samples.filter(s => s.ttftMs <= run.ttftSloMs && s.tpotMs <= run.tpotSloMs).length / run.durationSeconds;
}
function timeoutRate(run) {
  if (!run?.samples?.length || run.samples.some(s => s.error && !s.errorKind)) return null;
  return 100 * run.samples.filter(s => s.errorKind === 'timeout').length / run.samples.length;
}
function metricValue(run, metric) {
  if (!run) return null;
  if (metric.calculate) return metric.calculate(run);
  const result = run[metric.key];
  if (metric.count) return result?.samples ? result.total / result.samples : null;
  return result;
}

function MetricsTable({run, baseline, group}) {
  return <section className="benchmark-metric-group"><h3>{group.title}</h3><div className="benchmark-table benchmark-summary" role="region" aria-label={group.title} tabIndex="0">
    <table>
      <thead><tr>
        <th scope="col">Metric</th><th scope="col">Selected run</th>
        {baseline && <><th scope="col">Baseline</th><th scope="col">Change</th></>}
      </tr></thead>
      <tbody>{group.rows.map(metric => {
        const current = metricValue(run, metric);
        const prior = metricValue(baseline, metric);
        const change = Number.isFinite(current) && Number.isFinite(prior) ? current - prior : null;
        return <tr key={metric.key}>
          <th scope="row">{metric.label}</th>
          <td>{value(current, metric.unit)}</td>
          {baseline && <>
            <td>{value(prior, metric.unit)}</td>
            <td>{change > 0 && '+'}{value(change, metric.deltaUnit ?? metric.unit)}</td>
          </>}
        </tr>;
      })}</tbody>
    </table>
  </div></section>;
}

function LatencyTable({run, baseline}) {
  return <section className="benchmark-metric-group"><h3>Latency percentiles</h3>
    <div className="benchmark-table benchmark-summary" role="region" aria-label="Latency percentiles" tabIndex="0">
      <table><thead><tr><th scope="col">Metric</th>{percentiles.map(p => <th scope="col" key={p}>p{p}</th>)}</tr></thead>
        <tbody>{[['ttftMs', 'TTFT'], ['tpotMs', 'TPOT / average ITL'], ['latencyMs', 'End-to-end']].map(([field, label]) =>
          <React.Fragment key={field}><tr><th scope="row">{label}</th>{percentiles.map(p => <td key={p}>{value(percentile(run, field, Number(p)), 'ms')}</td>)}</tr>
          {baseline && <tr className="benchmark-baseline-row"><th scope="row">{label} · baseline</th>{percentiles.map(p => <td key={p}>{value(percentile(baseline, field, Number(p)), 'ms')}</td>)}</tr>}</React.Fragment>)}</tbody>
      </table>
    </div>
  </section>;
}

function value(number, unit = '') {
  return Number.isFinite(number) ? number.toLocaleString(undefined, {maximumFractionDigits: 2}) + (unit ? ' ' + unit : '') : '—';
}

export function runLabel(run) {
  return runName(run) + ' · ' + run.model + ' · ' + new Date(run.timestamp).toLocaleString() + ' · concurrency ' + run.concurrency;
}

export function runName(run) { return run.runNumber ? 'Run ' + run.runNumber : 'Run ' + run.id.replace(/^run-/, ''); }

function workloadDifferences(run, baseline) {
  const fields = [
    ['model', 'model'], ['route', 'measurement path'], ['prompt', 'prompt'], ['requests', 'request count'], ['concurrency', 'concurrency'],
    ['maxTokens', 'output cap'], ['temperature', 'temperature'], ['bypassCache', 'prefix cache mode'], ['runtimeImage', 'runtime image'], ['deployment', 'deployment spec'],
    ['deploymentUID', 'deployment identity'], ['deploymentGeneration', 'deployment generation'],
    ['artifactSpec', 'artifact source'], ['artifact', 'prepared artifact'],
  ];
  return fields.filter(([key]) => JSON.stringify(run[key]) !== JSON.stringify(baseline[key])).map(([, label]) => label);
}

function RequestSamples({run}) {
  const samples = run.samples ?? [];
  const entries = samples.map((sample, index) => ({sample, label: index + 1}));
  if (run.warmup) entries.unshift({sample: run.warmup, label: 'Warm-up'});
  if (entries.length === 0) return <p className="hint">No request samples were recorded.</p>;
  const axis = entries.reduce((max, {sample}) => Math.max(max, sample.latencyMs || 0), 1);
  return <>
    <h3>Individual requests</h3>
    <p className="hint">Each bar starts when its request was sent. Purple shows first-content wait. Blue shows the rest of the stream. Red shows time to failure. The warm-up stays outside the run summary. A dash means the measurement was unavailable.</p>
    <div className="benchmark-table" role="region" aria-label="Individual request metrics" tabIndex="0">
      <table>
        <thead><tr>
          <th scope="col">Request</th><th scope="col">Latency · {value(axis, 'ms')} scale</th>
          <th scope="col">First content</th><th scope="col">End to end</th><th scope="col">TPOT</th>
          <th scope="col">Input tokens</th><th scope="col">Cached</th><th scope="col">Uncached</th>
          <th scope="col">Output tokens</th><th scope="col">Engine prefill</th><th scope="col">Engine decode</th><th scope="col">Outcome</th>
        </tr></thead>
        <tbody>{entries.map(({sample, label}) => {
          const first = Math.min(sample.ttftMs, sample.latencyMs);
          const outcome = sample.finishReason === 'length' ? 'Output limit' : sample.finishReason || 'Completed';
          return <tr key={label}>
            <th scope="row">{label}</th>
            <td><div className="benchmark-bar" aria-hidden="true">
              {sample.error
                ? <span className="benchmark-bar-error" style={{width: 100 * sample.latencyMs / axis + '%'}}/>
                : <>
                  <span className="benchmark-bar-first" style={{width: 100 * first / axis + '%'}}/>
                  <span className="benchmark-bar-stream" style={{width: 100 * (sample.latencyMs - first) / axis + '%'}}/>
                </>}
            </div></td>
            <td>{value(sample.error ? null : sample.ttftMs, 'ms')}</td>
            <td>{value(sample.error ? null : sample.latencyMs, 'ms')}</td>
            <td>{value(sample.tpotMs, 'ms')}</td>
            <td>{value(sample.inputTokens)}</td>
            <td>{value(sample.cachedTokens)}</td>
            <td>{value(sample.uncachedTokens)}</td>
            <td>{value(sample.outputTokens)}</td>
            <td>{value(sample.prefillMs, 'ms')}</td>
            <td>{value(sample.decodeMs, 'ms')}</td>
            <td>{sample.error ? <>
              {sample.latencyMs > 0 && value(sample.latencyMs, 'ms') + ' to failure · '}
              {sample.error}
            </> : outcome}</td>
          </tr>;
        })}</tbody>
      </table>
    </div>
  </>;
}

export function BenchmarkResults({run, baseline}) {
  const [view, setView] = useState('overview');
  const differences = baseline ? workloadDifferences(run, baseline) : [];
  return <div className="benchmark-results">
    <dl className="run-summary">
      <div><dt>Requests succeeded</dt><dd>{run.successes} / {run.requests}</dd></div>
      <div><dt>p95 time to first token</dt><dd>{value(percentile(run, 'ttftMs', 95), 'ms')}</dd></div>
      <div><dt>Output throughput</dt><dd>{value(run.outputTokensPerSecond, 'tok/s')}</dd></div>
      <div><dt>Measured duration</dt><dd>{value(run.durationSeconds, 's')}</dd></div>
    </dl>
    {run.errors > 0 && <p className="benchmark-warning">{run.errors} {run.errors === 1 ? 'request failed' : 'requests failed'}. <button type="button" className="quiet" onClick={() => setView('requests')}>Inspect requests</button></p>}
    {baseline && <div className="benchmark-comparison">
      <p>{baseline.successes} / {baseline.requests} baseline requests succeeded. {differences.length
        ? 'Settings that differ: ' + differences.join(', ') + '.'
        : 'Recorded workload and deployment settings match.'}</p>
    </div>}
    <div className="subnav result-views" role="group" aria-label="Benchmark result views">
      {Object.entries(resultViews).map(([id, label]) =>
        <button key={id} type="button" className={view === id ? 'selected' : ''}
          aria-pressed={view === id} onClick={() => setView(id)}>{label}</button>)}
    </div>
    {view === 'overview' && <>
      <LatencyTable run={run} baseline={baseline}/>
      <p className="hint">TPOT coverage: {run.tpotSamples ?? 0}/{run.successes} successful requests{run.successes > 0 && run.successes < 20 ? ' · Tail percentiles are sensitive to small samples' : ''}</p>
    </>}
    {view === 'metrics' && <>
      <div className="benchmark-metric-grid">{metrics.slice(1).map(group => <MetricsTable key={group.title} run={run} baseline={baseline} group={group}/>)}</div>
      <p className="hint">A dash indicates the metric is unavailable.</p>
      <details className="model-details"><summary>Metric definitions and coverage</summary>
        <p className="hint">Percentiles use the nearest-rank method. TPOT percentiles describe per-request averages. {run.ttftSloMs && run.tpotSloMs ? `Goodput limits: TTFT ≤ ${run.ttftSloMs} ms and TPOT ≤ ${run.tpotSloMs} ms.` : 'Set both SLO limits before a run to calculate goodput.'}</p>
        <dl className="benchmark-glossary">{metrics.flatMap((group, index) => group.rows.filter(metric => metric.detail && (index !== 0 || metric.key.endsWith('50'))).map(metric => <div key={group.title + metric.key}><dt>{metric.label}</dt><dd>{metric.detail}</dd></div>))}</dl>
      </details>
    </>}
    {view === 'requests' && <RequestSamples run={run}/>}
    {view === 'workload' && <section aria-label="Saved workload and deployment">
      <dl className="detail-list">
        <dt>Concurrency</dt><dd>{run.concurrency}</dd>
        <dt>Output cap</dt><dd>{run.maxTokens} tokens</dd>
        <dt>Temperature</dt><dd>{run.temperature ?? 'Model default'}</dd>
        <dt>Prefix cache</dt><dd>{run.bypassCache ? 'Bypassed' : 'Runtime default'}</dd>
        {run.runtimeImage && <><dt>Runtime image</dt><dd>{run.runtimeImage}</dd></>}
        {run.deployment?.runtimeProfile && <><dt>Runtime profile</dt><dd>{run.deployment.runtimeProfile.id} · {run.deployment.runtimeProfile.version}</dd></>}
        {run.deployment?.resources && <><dt>Per replica</dt><dd>{run.deployment.resources.cpu} CPU · {run.deployment.resources.memory} memory</dd></>}
        {run.deployment?.replicas && <><dt>Replicas</dt><dd>{run.deployment.replicas}</dd></>}
        {run.artifactSpec && <><dt>Artifact</dt><dd>{run.artifactSpec.repository} · {run.artifactSpec.revision} · {run.artifactSpec.filename}</dd></>}
      </dl>
      <p className="benchmark-saved-prompt">{run.prompt}</p>
    </section>}
  </div>;
}
