import React, {useEffect, useState} from 'react';
import {api} from '../../api/client';

const types = [
  ['models', 'Models (CR)', 'A registered model and its configuration.'],
  ['modelartifacts', 'ModelArtifacts (CR)', 'Model files and their preparation status.'],
  ['modeldeployments', 'ModelDeployments (CR)', 'The desired inference deployment and its status.'],
  ['deployments', 'Deployments', 'Controllers that maintain application pods.'],
  ['pods', 'Pods', 'Running or pending workloads and container status.'],
  ['services', 'Services', 'Stable network endpoints for workloads.'],
  ['secrets', 'Secrets', 'Names and metadata only; secret values are hidden.'],
  ['jobs', 'Jobs', 'Run-to-completion workloads, such as artifact preparation.'],
  ['persistentvolumeclaims', 'PersistentVolumeClaims', 'Storage requested by workloads.'],
  ['events', 'Events', 'Recent cluster activity and warnings in this namespace.'],
];

function age(timestamp) {
  if (!timestamp || !Number.isFinite(Date.parse(timestamp))) return '—';
  const seconds = Math.max(0, Math.floor((Date.now() - Date.parse(timestamp)) / 1000));
  if (seconds < 60) return `${seconds}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`;
  return `${Math.floor(seconds / 86400)}d`;
}

function resourceSummary(item, type) {
  const status = item.status || {}, spec = item.spec || {}, meta = item.metadata || {};
  const conditions = status.conditions || [];
  const ready = conditions.find(c => c.type === 'Ready');
  let state = status.phase || (ready ? (ready.status === 'True' ? 'Ready' : ready.status === 'False' ? 'Not ready' : 'Unknown') : 'Unknown');
  let tone = ready?.status === 'True' ? 'good' : ready?.status === 'False' ? 'warning' : 'neutral';
  const fields = [];
  const add = (label, value) => { if (value !== undefined && value !== null && value !== '') fields.push([label, String(value)]); };
  if (type === 'pods') {
    const containers = status.containerStatuses || [];
    const waiting = containers.find(c => c.state?.waiting)?.state.waiting;
    const terminated = containers.find(c => c.state?.terminated && c.state.terminated.exitCode !== 0)?.state.terminated;
    state = meta.deletionTimestamp ? 'Terminating' : waiting?.reason || terminated?.reason || status.phase || 'Unknown';
    tone = state === 'Running' && conditions.some(c => c.type === 'Ready' && c.status === 'True') ? 'good' : ['Failed', 'CrashLoopBackOff', 'Error', 'ImagePullBackOff', 'ErrImagePull'].includes(state) ? 'warning' : 'neutral';
    add('Ready', `${containers.filter(c => c.ready).length}/${(spec.containers || []).length} containers`);
    add('Restarts', containers.reduce((sum, c) => sum + (c.restartCount || 0), 0));
    add('Node', spec.nodeName); add('Pod IP', status.podIP);
    add('Reason', waiting?.message || terminated?.message || status.message);
  } else if (type === 'deployments') {
    const desired = spec.replicas ?? 1, available = status.availableReplicas ?? 0;
    const current = (status.observedGeneration ?? 0) >= (meta.generation ?? 0);
    state = !current ? 'Reconciling' : desired === 0 ? 'Scaled to zero' : available >= desired ? 'Available' : 'Not ready';
    tone = state === 'Available' ? 'good' : state === 'Not ready' ? 'warning' : 'neutral';
    add('Available', `${available}/${desired} replicas`); add('Ready', `${status.readyReplicas ?? 0}/${desired} replicas`);
    add('Updated', status.updatedReplicas ?? 0);
  } else if (type === 'jobs') {
    const complete = conditions.find(c => c.type === 'Complete' && c.status === 'True');
    const failed = conditions.find(c => c.type === 'Failed' && c.status === 'True');
    state = failed ? 'Failed' : complete ? 'Complete' : status.active ? 'Running' : 'Pending';
    tone = failed ? 'warning' : complete ? 'good' : 'neutral';
    add('Succeeded', status.succeeded ?? 0); add('Active', status.active ?? 0); add('Failed', status.failed ?? 0);
    add('Reason', failed?.message || failed?.reason);
  } else if (type === 'services') {
    state = spec.type || 'ClusterIP'; tone = 'neutral';
    add('Cluster IP', spec.clusterIP); add('Ports', (spec.ports || []).map(p => `${p.port}${p.protocol ? '/' + p.protocol : ''}`).join(', '));
    add('Selector', Object.entries(spec.selector || {}).map(([k, v]) => `${k}=${v}`).join(', '));
  } else if (type === 'persistentvolumeclaims') {
    state = status.phase || 'Unknown'; tone = state === 'Bound' ? 'good' : state === 'Lost' ? 'warning' : 'neutral';
    add('Capacity', status.capacity?.storage || spec.resources?.requests?.storage); add('Storage class', spec.storageClassName); add('Volume', spec.volumeName);
  } else if (type === 'secrets') {
    state = 'Metadata only'; tone = 'neutral';
  } else if (type === 'events') {
    state = item.type || 'Unknown'; tone = state === 'Warning' ? 'warning' : 'neutral';
    add('Reason', item.reason); add('Object', item.involvedObject ? `${item.involvedObject.kind || ''}/${item.involvedObject.name || ''}` : '');
    add('Count', item.count); add('Message', item.message); add('Last seen', item.lastTimestamp ? age(item.lastTimestamp) + ' ago' : '');
  } else {
    if (status.observedGeneration != null && meta.generation != null && status.observedGeneration < meta.generation) {
      state = 'Reconciling'; tone = 'neutral';
    } else if (!ready && status.phase) {
      tone = ['Ready', 'Succeeded', 'Available'].includes(status.phase) ? 'good' : ['Failed', 'Error'].includes(status.phase) ? 'warning' : 'neutral';
    }
    add('Phase', status.phase); add('Reason', ready?.reason || status.reason); add('Message', ready?.message || status.message);
    add('Generation', meta.generation); add('Observed', status.observedGeneration);
  }
  if (type !== 'events') add('Age', age(meta.creationTimestamp));
  return {state, tone, fields, conditions};
}

function ResourceCard({item, type}) {
  const {state, tone, fields, conditions} = resourceSummary(item, type);
  return <article className="card kube-card">
    <div className="kube-card-header"><div><strong>{item.metadata?.name}</strong><span className="kube-kind">{item.kind || type}</span></div>
      <span className={`kube-state kube-state-${tone}`}>{state}</span></div>
    <dl className="kube-facts">{fields.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
    {conditions.length > 0 && <details className="kube-details"><summary>Conditions ({conditions.length})</summary>
      <div className="kube-conditions">{conditions.map((c, i) => <div key={c.type + i}><strong>{c.type}</strong> · {c.status}{c.reason ? ` · ${c.reason}` : ''}{c.message && <p>{c.message}</p>}</div>)}</div>
    </details>}
    <details className="kube-details"><summary>Resource JSON</summary><pre>{JSON.stringify(item, null, 2)}</pre></details>
  </article>;
}

export function Kubernetes() {
  const [type, setType] = useState(types[0][0]);
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setData(null); setError(''); setLoading(true);
    api.kubernetes(type, '', controller.signal).then(result => {
      setData(result); setLoading(false);
    }).catch(err => { if (!controller.signal.aborted) { setError(err.message); setLoading(false); } });
    return () => controller.abort();
  }, [type, revision]);

  async function loadMore() {
    setLoading(true); setError('');
    try {
      const result = await api.kubernetes(type, data.continue);
      setData(previous => ({...result, items: [...previous.items, ...result.items]}));
    } catch (err) { setError(err.message); }
    finally { setLoading(false); }
  }

  return <section className="kubernetes-view">
    <div className="list-heading"><div><h2>Kubernetes resources</h2>
      <p>Explore the lab namespace. Select a resource to inspect its spec, status and metadata.</p></div>
      <button type="button" onClick={() => setRevision(value => value + 1)} disabled={loading}>Refresh</button>
    </div>
    <div className="kubernetes-controls"><label htmlFor="resource-type">Resource type</label>
      <select id="resource-type" value={type} disabled={loading} onChange={event => setType(event.target.value)}>
        {types.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select>
      <p>{types.find(item => item[0] === type)?.[2]}</p>
    </div>
    {data && <p>Namespace: <strong>{data.namespace}</strong> · {data.items.length} resource{data.items.length === 1 ? '' : 's'} loaded</p>}
    {error && <div className="error" role="alert">{error}</div>}
    {loading && !data && <div className="card">Loading resources…</div>}
    {data && data.items.length === 0 && <div className="card empty-state">No resources found.</div>}
    {data?.items.map(item => <ResourceCard key={item.metadata?.uid || item.metadata?.name} item={item} type={type}/>)}
    {data?.continue && <button type="button" disabled={loading} onClick={loadMore}>{loading ? 'Loading…' : 'Load more'}</button>}
  </section>;
}
