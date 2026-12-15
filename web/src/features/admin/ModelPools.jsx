import React, {useEffect, useState} from 'react';
import {api, modelRequest} from '../../api/client';
import {Badge} from '../../components/Badge';

const policies = {'least-inflight': 'Least active requests', 'round-robin': 'Round robin', priority: 'Priority order', 'runtime-queue': 'Shortest runtime queue', 'prefix-affinity': 'Prompt prefix affinity'};

function runtimeLabel(item) {
  if (!item) return '—';
  if (item.model.openAIModel) return 'OpenAI';
  return item.deploymentSpec?.runtime || item.model.runtime || '—';
}

function formatMetric(value, percent = false) {
  return typeof value === 'number' && Number.isFinite(value) ? (percent ? (value * 100).toFixed(1) + '%' : value) : '—';
}

export function ModelPools({models, catalogAvailable, onManageRoutes}) {
  const [routes, setRoutes] = useState(null);
  const [routingMetrics, setRoutingMetrics] = useState(null);
  const [routeError, setRouteError] = useState('');
  const [metricsError, setMetricsError] = useState('');
  const [selected, setSelected] = useState('');
  const [runtimeMetrics, setRuntimeMetrics] = useState({});

  useEffect(() => {
    const controller = new AbortController();
    let pending = false;
    async function refresh() {
      if (pending) return;
      pending = true;
      const [routeResult, metricResult] = await Promise.allSettled([api.gatewayRoutes(controller.signal), api.gatewayRoutingMetrics(controller.signal)]);
      if (!controller.signal.aborted) {
        if (routeResult.status === 'fulfilled') { setRoutes(routeResult.value); setRouteError(''); }
        else { setRoutes(null); setRouteError(routeResult.reason.message); }
        if (metricResult.status === 'fulfilled') { setRoutingMetrics(metricResult.value); setMetricsError(''); }
        else { setRoutingMetrics(null); setMetricsError(metricResult.reason.message); }
      }
      pending = false;
    }
    refresh();
    const timer = setInterval(refresh, 5000);
    return () => { controller.abort(); clearInterval(timer); };
  }, []);

  const routeIDs = Object.keys(routes || {});
  const activeRoute = routes && Object.hasOwn(routes, selected) ? selected : routeIDs[0];
  const route = routes?.[activeRoute];
  const byID = new Map(models.map(item => [item.model.id, item]));
  const runtimeIDs = (route?.targets || []).filter(id => {
    const item = byID.get(id);
    return catalogAvailable && item?.status === 'READY' && item?.deploymentSpec?.runtime === 'vllm';
  });
  const runtimeKey = runtimeIDs.join(',');

  useEffect(() => {
    const controller = new AbortController();
    let pending = false;
    setRuntimeMetrics({});
    async function refresh() {
      if (!runtimeKey || pending) return;
      pending = true;
      const ids = runtimeKey.split(',');
      const values = await Promise.allSettled(ids.map(id => modelRequest(id, '/metrics', {signal: controller.signal})));
      if (!controller.signal.aborted) {
        setRuntimeMetrics(Object.fromEntries(ids.map((id, index) => [id, values[index].status === 'fulfilled' ? values[index].value : null])));
      }
      pending = false;
    }
    refresh();
    const timer = setInterval(refresh, 15000);
    return () => { controller.abort(); clearInterval(timer); };
  }, [runtimeKey, activeRoute]);

  return <section className="card" aria-labelledby="pools-heading">
    <div className="list-heading"><div><h2 id="pools-heading">Model pools</h2>
      <p>Each pool is a gateway route and its configured model deployments.</p></div>
      <button type="button" onClick={onManageRoutes}>Manage routes</button>
    </div>
    {routeError && <p className="error" role="alert">Could not load routes: {routeError}</p>}
    {routes === null && !routeError && <p role="status">Loading model pools…</p>}
    {routes && !routeIDs.length && <p>No model pools yet. Create a route to group models.</p>}
    {route && <>
      <label>Model pool<select value={activeRoute} onChange={event => setSelected(event.target.value)}>
        {routeIDs.map(id => <option key={id} value={id}>{id}</option>)}
      </select></label>
      <p><strong>Policy:</strong> {policies[route.policy || 'least-inflight'] || route.policy} · <strong>Ready:</strong> {catalogAvailable ? `${route.targets.filter(id => byID.get(id)?.status === 'READY').length} / ${route.targets.length}` : 'Unavailable'}</p>
      {!catalogAvailable && <p role="status">Model status and configuration are unavailable or may be stale.</p>}
      {metricsError && <p role="status">Routing activity unavailable: {metricsError}</p>}
      <div className="benchmark-table" role="region" aria-label="Pool model deployments" tabIndex="0"><table>
        <thead><tr><th>Model</th><th>Status</th><th>Runtime</th><th>Configured replicas</th><th>CPU / memory requested per replica</th><th>Selections</th><th>Active routed requests</th></tr></thead>
        <tbody>{route.targets.map(id => {
          const item = byID.get(id), spec = item?.deploymentSpec, resources = spec?.resources;
          const selections = routingMetrics?.selections?.[activeRoute]?.[id];
          return <tr key={id}>
            <th scope="row">{item?.model.name || id}{item && item.model.name !== id && <div className="hint">{id}</div>}</th>
            <td>{catalogAvailable ? item ? <Badge value={item.status}/> : 'Not registered' : 'Unavailable'}</td>
            <td>{runtimeLabel(item)}</td><td>{spec?.replicas ?? (spec ? 1 : '—')}</td>
            <td>{resources ? `${resources.cpu || '—'} CPU / ${resources.memory || '—'}` : '—'}</td>
            <td>{routingMetrics ? selections ?? 0 : '—'}</td><td>{routingMetrics ? routingMetrics.active?.[id] ?? 0 : '—'}</td>
          </tr>;
        })}</tbody>
      </table></div>
      {runtimeIDs.length > 0 && <div className="benchmark-table" role="region" aria-label="Sampled runtime metrics" tabIndex="0"><table>
        <thead><tr><th>vLLM model</th><th>Running</th><th>Waiting</th><th>KV cache usage</th><th>Sample time</th></tr></thead>
        <tbody>{runtimeIDs.map(id => {
          const metric = runtimeMetrics[id];
          return <tr key={id}><th scope="row">{id}</th><td>{formatMetric(metric?.values?.requestsRunning)}</td><td>{formatMetric(metric?.values?.requestsWaiting)}</td><td>{formatMetric(metric?.values?.kvCacheUsage, true)}</td><td>{metric?.timestamp ? new Date(metric.timestamp).toLocaleTimeString() : metric === null ? 'Unavailable' : 'Loading…'}</td></tr>;
        })}</tbody>
      </table></div>}
      <p className="hint">CPU and memory are configured requests, not measured usage. Runtime metrics sample one vLLM replica every 15 seconds; other runtimes are not sampled. Selections are for this route; active requests include all routes to that target in this platform process. Counts reset on gateway configuration changes or restart.</p>
    </>}
  </section>;
}
