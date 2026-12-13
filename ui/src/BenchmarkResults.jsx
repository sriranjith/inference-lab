import React from 'react';

const metrics = [
  {title: 'Latency', rows: [
    {key: 'p50TtftMs', label: 'TTFT (p50)', unit: 'ms', detail: 'Request start to first visible text. A chunk may contain several tokens.'},
    {key: 'p95TtftMs', label: 'TTFT (p95)', unit: 'ms'},
    {key: 'p50LatencyMs', label: 'End-to-end latency (p50)', unit: 'ms', detail: 'Request start through the stream completion marker.'},
    {key: 'p95LatencyMs', label: 'End-to-end latency (p95)', unit: 'ms'},
    {key: 'p50TpotMs', label: 'Time per output token (p50)', unit: 'ms', detail: 'Time between first and last text chunks divided by output tokens minus one.'},
    {key: 'p95TpotMs', label: 'Time per output token (p95)', unit: 'ms'},
    {key: 'p50PrefillMs', label: 'Engine prefill (p50)', unit: 'ms', detail: 'Prompt evaluation time reported by the runtime.'},
    {key: 'p50DecodeMs', label: 'Engine decode (p50)', unit: 'ms', detail: 'Generation time reported by the runtime.'},
  ]},
  {title: 'Tokens and prefix cache', rows: [
    {key: 'inputTokens', label: 'Input tokens / request', count: true},
    {key: 'outputTokens', label: 'Output tokens / request', count: true},
    {key: 'cachedTokens', label: 'Cached input tokens / request', count: true},
    {key: 'uncachedTokens', label: 'Uncached input tokens / request', count: true},
    {key: 'cacheHitPercent', label: 'Input token cache reuse', unit: '%', deltaUnit: 'pp', detail: 'Cached tokens divided by input tokens from requests with cache data.'},
  ]},
  {title: 'Throughput', rows: [
    {key: 'outputTokensPerSecond', label: 'Output token throughput', unit: 'tok/s', detail: 'Successful output tokens across all workers per measured second.'},
    {key: 'requestsPerSecond', label: 'Request throughput', unit: 'req/s', detail: 'Successful requests per measured second, including time spent on failed attempts.'},
  ]},
];

function metricValue(run, metric) {
  const result = run?.[metric.key];
  if (metric.count) return result?.samples ? result.total / result.samples : null;
  return result;
}

function MetricsTable({run, baseline, group}) {
  return <div className="benchmark-table benchmark-summary" role="region" aria-label={group.title} tabIndex="0">
    <table>
      <thead><tr>
        <th scope="col">{group.title}</th><th scope="col">Selected run</th>
        {baseline && <><th scope="col">Baseline</th><th scope="col">Change</th></>}
      </tr></thead>
      <tbody>{group.rows.map(metric => {
        const current = metricValue(run, metric);
        const prior = metricValue(baseline, metric);
        const change = Number.isFinite(current) && Number.isFinite(prior) ? current - prior : null;
        return <tr key={metric.key}>
          <th scope="row">{metric.label}{metric.detail && <span className="benchmark-metric-detail">{metric.detail}</span>}</th>
          <td>{value(current, metric.unit)}
            {metric.count && run[metric.key].samples > 0 && <span className="benchmark-metric-detail">
              {value(run[metric.key].total)} total · {run[metric.key].samples}/{run.successes} reported
            </span>}
          </td>
          {baseline && <>
            <td>{value(prior, metric.unit)}
              {metric.count && baseline[metric.key].samples > 0 && <span className="benchmark-metric-detail">
                {value(baseline[metric.key].total)} total · {baseline[metric.key].samples}/{baseline.successes} reported
              </span>}
            </td>
            <td>{change > 0 && '+'}{value(change, metric.deltaUnit ?? metric.unit)}</td>
          </>}
        </tr>;
      })}</tbody>
    </table>
  </div>;
}

function value(number, unit = '') {
  return Number.isFinite(number) ? number.toLocaleString(undefined, {maximumFractionDigits: 2}) + (unit ? ' ' + unit : '') : '—';
}

export function runLabel(run) {
  return run.model + ' · ' + new Date(run.timestamp).toLocaleString() + ' · concurrency ' + run.concurrency;
}

function workloadDifferences(run, baseline) {
  const fields = [
    ['model', 'model'], ['prompt', 'prompt'], ['requests', 'request count'], ['concurrency', 'concurrency'],
    ['maxTokens', 'output cap'], ['temperature', 'temperature'], ['bypassCache', 'prefix cache mode'], ['runtimeImage', 'runtime image'], ['deployment', 'deployment spec'],
    ['deploymentUID', 'deployment identity'], ['deploymentGeneration', 'deployment generation'],
    ['artifactSpec', 'artifact source'], ['artifact', 'prepared artifact'],
  ];
  return fields.filter(([key]) => JSON.stringify(run[key]) !== JSON.stringify(baseline[key])).map(([, label]) => label);
}

function RequestSamples({run}) {
  const samples = [run.warmup, ...run.samples];
  const axis = Math.max(1, ...samples.map(sample => sample.latencyMs || 0));
  if (samples.length === 0) return null;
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
        <tbody>{samples.map((sample, index) => {
          const first = Math.min(sample.ttftMs, sample.latencyMs);
          const outcome = sample.finishReason === 'length' ? 'Output limit' : sample.finishReason || 'Completed';
          return <tr key={index}>
            <th scope="row">{index === 0 ? 'Warm-up' : index}</th>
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
  const differences = baseline ? workloadDifferences(run, baseline) : [];
  return <div className="benchmark-results">
    <p>{run.successes} / {run.requests} succeeded · {run.errors} failed · {value(run.durationSeconds, 's')} measured</p>
    {baseline && <div className="benchmark-comparison">
      <p>{baseline.successes} / {baseline.requests} baseline requests succeeded. {differences.length
        ? 'Settings that differ: ' + differences.join(', ') + '.'
        : 'Recorded workload and deployment settings match.'}</p>
    </div>}
    {metrics.map(group => <MetricsTable key={group.title} run={run} baseline={baseline} group={group}/>)}
    {run.successes > 0 && run.successes < 20 && <p className="benchmark-warning">
      The selected run has fewer than 20 successful samples. Its p95 is the slowest successful request.
    </p>}
    {baseline && baseline.successes > 0 && baseline.successes < 20 && <p className="hint">
      The baseline has fewer than 20 successful samples. Its p95 estimates are sensitive to slow requests.
    </p>}
    <p className="hint">Decode coverage {run.tpotSamples} / {run.successes} successful requests. The estimate needs usage with multiple output tokens, separate visible text chunks, and a stream without reported reasoning chunks.</p>
    <RequestSamples run={run}/>
    <details className="model-details">
      <summary>Saved workload and deployment</summary>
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
    </details>
  </div>;
}
