import React, {useEffect, useState} from 'react';
import {api} from '../api';
import {ModelPools} from './ModelPools';

export function Gateway({models = [], catalogAvailable}) {
  const [section, setSection] = useState('routing');
  return <>
    <nav className="subnav admin-subnav" aria-label="Gateway pages">
      {[['routing', 'Model routing'], ['pools', 'Model pools'], ['clients', 'Clients & keys'], ['usage', 'Usage']].map(([id, label]) =>
        <button key={id} className={section === id ? 'selected' : ''} aria-current={section === id ? 'page' : undefined} onClick={() => setSection(id)}>{label}</button>)}
    </nav>
    <div hidden={section !== 'routing'}><Routing models={models}/></div>
    {section === 'pools' && <ModelPools models={models} catalogAvailable={catalogAvailable} onManageRoutes={() => setSection('routing')}/>}
    <div hidden={section !== 'clients'}><Clients/></div>
    <div hidden={section !== 'usage'}><GatewayUsage/></div>
  </>;
}

function GatewayUsage() {
  const [metrics, setMetrics] = useState(null);
  const [error, setError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    async function refresh() {
      try { const data = await api.gatewayMetrics(controller.signal); if (!controller.signal.aborted) { setMetrics(data); setError(''); } }
      catch (e) { if (!controller.signal.aborted) { setMetrics(null); setError(e.message); } }
    }
    refresh(); const timer = setInterval(refresh, 5000);
    return () => { controller.abort(); clearInterval(timer); };
  }, []);
  return <section className="card">
    <h2>Inference gateway</h2>
    <p>Client usage for the authenticated gateway endpoint. Counters are local to this platform process and reset on restart.</p>
    <p><strong>Endpoint:</strong> <code>POST /v1/chat/completions</code></p>
    {error && <p role="status">{error === 'gateway is not configured' ? 'Gateway is not configured. Add the inference-gateway Secret and restart the platform.' : 'Gateway metrics unavailable: ' + error}</p>}
    {!error && metrics && Object.keys(metrics).length === 0 && <p>No authenticated requests recorded yet.</p>}
    {metrics && Object.keys(metrics).length > 0 && <div className="benchmark-table" role="region" aria-label="Gateway client metrics" tabIndex="0"><table>
      <thead><tr><th>Client</th><th>Requests</th><th>Rejected</th><th>Completed</th><th>Failed</th><th>Interrupted</th><th>Reported input tokens</th><th>Reported output tokens</th><th>Usage reports</th></tr></thead>
      <tbody>{Object.entries(metrics).map(([id, m]) => <tr key={id}><th scope="row">{id}</th><td>{m.Requests}</td><td>{m.Rejected}</td><td>{m.Completed}</td><td>{m.Failed}</td><td>{m.Interrupted}</td><td>{m.InputTokens}</td><td>{m.OutputTokens}</td><td>{m.UsageResponses}</td></tr>)}</tbody>
    </table></div>}
    <p className="hint">Token counts include only responses that reported usage. Policies are configured through the Kubernetes Secret; the local Admin API has separate access rules.</p>
  </section>;
}

function Routing({models}) {
  const [routes,setRoutes]=useState({});const [name,setName]=useState('');const [editing,setEditing]=useState(false);const [targets,setTargets]=useState([]);const [policy,setPolicy]=useState('least-inflight');const [error,setError]=useState('');const [busy,setBusy]=useState(false);const [routingMetrics,setRoutingMetrics]=useState(null);
  async function refresh(){try{setRoutes(await api.gatewayRoutes());setError('')}catch(e){setError(e.message)}}
  useEffect(()=>{refresh()},[]);
  useEffect(()=>{const controller=new AbortController();const poll=()=>api.gatewayRoutingMetrics(controller.signal).then(setRoutingMetrics,()=>{});poll();const timer=setInterval(poll,5000);return()=>{controller.abort();clearInterval(timer)}},[]);
  async function save(next){setBusy(true);setError('');try{await api.saveGatewayRoutes(next);setRoutes(next);setName('');setEditing(false);setTargets([]);setPolicy('least-inflight')}catch(e){setError(e.message)}finally{setBusy(false)}}
  function moveTarget(index, delta) { const next = [...targets]; const other = index + delta; [next[index], next[other]] = [next[other], next[index]]; setTargets(next); }
  return <section className="card"><h2>Intelligent model routing</h2>
    <p>Create a logical model ID and choose how requests are distributed across ready targets.</p>
    {error && <p className="error" role="alert">{error}</p>}
    {Object.keys(routes).length>0 && <div className="benchmark-table" role="region" aria-label="Model routing groups" tabIndex="0"><table><thead><tr><th>Route ID</th><th>Policy</th><th>Target models</th><th>Actions</th></tr></thead><tbody>{Object.entries(routes).map(([id,r])=><tr key={id}><th scope="row">{id}</th><td>{r.policy || 'least-inflight'}</td><td>{r.targets.join(', ')}</td><td><button disabled={busy} onClick={()=>{setName(id);setEditing(true);setTargets(r.targets);setPolicy(r.policy || 'least-inflight');document.getElementById('route-form').open = true}}>Edit</button> <button disabled={busy} onClick={()=>{if(window.confirm('Delete route '+id+'?')){const next={...routes};delete next[id];save(next)}}}>Delete</button></td></tr>)}</tbody></table></div>}
    {routingMetrics && Object.keys(routingMetrics.selections || {}).length > 0 && <div className="benchmark-table" role="region" aria-label="Routing decisions" tabIndex="0"><table><thead><tr><th>Route</th><th>Target</th><th>Selections</th><th>Active routed requests</th></tr></thead><tbody>{Object.entries(routingMetrics.selections).flatMap(([group,values])=>Object.entries(values).map(([target,count])=><tr key={group+':'+target}><td>{group}</td><td>{target}</td><td>{count}</td><td>{routingMetrics.active?.[target] || 0}</td></tr>))}</tbody></table></div>}
    {routingMetrics && Object.entries(routingMetrics.fallbacks || {}).some(([, count]) => count > 0) && <p role="status">Queue telemetry unavailable: {Object.entries(routingMetrics.fallbacks).filter(([, count])=>count>0).map(([route,count])=>`${route}: ${count} fallback${count === 1 ? '' : 's'}`).join(', ')} to local least active.</p>}
    <details id="route-form"><summary>Create or edit route</summary><form onSubmit={e=>{e.preventDefault();save({...routes,[name]:{targets,policy}})}}><fieldset disabled={busy}>
      <label>Route ID<input value={name} disabled={editing} onChange={e=>setName(e.target.value)} pattern="[a-z0-9]([-a-z0-9]*[a-z0-9])?" maxLength="50" required/></label>
      <label>Routing policy<select value={policy} onChange={e=>setPolicy(e.target.value)}><option value="least-inflight">Least active requests</option><option value="round-robin">Round robin</option><option value="priority">Priority order</option><option value="runtime-queue">Shortest runtime queue (vLLM)</option><option value="prefix-affinity">Prompt prefix affinity</option></select></label>
      <p className="hint">{policy === 'priority' ? 'Use the first ready target in the order below.' : policy === 'round-robin' ? 'Rotate between ready targets for each request.' : policy === 'runtime-queue' ? 'Choose the shortest vLLM waiting queue, then fewest running requests. If any ready target lacks metrics, use local least active.' : policy === 'prefix-affinity' ? 'Consistently select a target for the same client and first message. This may improve cache reuse; it does not verify cache hits or balance load.' : 'Choose the ready target with the fewest active routed requests; ties rotate.'}</p>
      <p>Select registered models. Only ready targets receive new requests.</p>
      {models.map(({model,status})=><label className="benchmark-checkbox" key={model.id}><input type="checkbox" checked={targets.includes(model.id)} onChange={e=>setTargets(e.target.checked?[...targets,model.id]:targets.filter(x=>x!==model.id))}/>{model.name} · {model.id} · {status}</label>)}
      {targets.length > 0 && <><p>Target order{policy === 'priority' ? ' (highest priority first)' : ''}:</p><ol>{targets.map((target, index)=><li key={target}>{target} <button type="button" aria-label={'Move '+target+' up'} disabled={index === 0} onClick={()=>moveTarget(index,-1)}>↑</button> <button type="button" aria-label={'Move '+target+' down'} disabled={index === targets.length-1} onClick={()=>moveTarget(index,1)}>↓</button></li>)}</ol></>}
      <button className="primary" disabled={!targets.length}>Save route</button>
      {editing && <button type="button" onClick={()=>{setEditing(false);setName('');setTargets([]);setPolicy('least-inflight')}}>Cancel edit</button>}
    </fieldset></form></details>
    <p className="hint">Authorize the route ID in each client's allowed models. Choose targets suitable for the same tasks. Runtime metrics include direct and other gateway traffic seen by one backend selected by each Service, not all runtime replicas. Local active counts cover this process only. Readiness is checked before selection; requests are not retried if a target later fails. Updates reset gateway counters and limits.</p>
  </section>;
}

const defaults = {id:'', models:'', requestsPerMinute:'60', estimatedTokensPerMinute:'100000', maxInputBytes:'16000', maxOutputTokens:'256', maxConcurrent:'2', timeoutSeconds:'120'};
const limits = [['requestsPerMinute','Requests per minute',100000], ['estimatedTokensPerMinute','Estimated tokens per minute',10000000], ['maxInputBytes','Maximum input bytes',65536], ['maxOutputTokens','Maximum output tokens',1024], ['maxConcurrent','Concurrent requests',1000], ['timeoutSeconds','Timeout seconds',180]];

function Clients() {
  const [clients,setClients]=useState(null);
  const [form,setForm]=useState(defaults);
  const [editing,setEditing]=useState(false);
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState('');
  const [newKey,setNewKey]=useState('');
  const [copyStatus,setCopyStatus]=useState('');
  async function refresh(){try{setClients(await api.gatewayClients());setError('')}catch(e){setError(e.message)}}
  useEffect(()=>{refresh()},[]);
  async function save(e){
    e.preventDefault();setBusy(true);setError('');setNewKey('');setCopyStatus('');
    const body={...form,models:form.models.split(',').map(x=>x.trim()).filter(Boolean)};
    limits.forEach(([key])=>{body[key]=Number(form[key])});
    try{const result=editing?await api.gatewayClientUpdate(form.id,body):await api.gatewayClientCreate(body);if(result.apiKey)setNewKey(result.apiKey);setForm(defaults);setEditing(false);await refresh()}
    catch(err){setError(err.message)}finally{setBusy(false)}
  }
  async function action(client, rotate){
    if(!window.confirm((rotate?'Rotate the key for ':'Revoke access for ')+client.id+'?'))return;
    setBusy(true);setError('');setNewKey('');setCopyStatus('');try{const result=rotate?await api.gatewayClientRotate(client.id):await api.gatewayClientRevoke(client.id);if(result.apiKey)setNewKey(result.apiKey);await refresh()}catch(err){setError(err.message)}finally{setBusy(false)}
  }
  async function copyKey(){try{if(!navigator.clipboard?.writeText)throw new Error('Clipboard unavailable');await navigator.clipboard.writeText(newKey);setCopyStatus('Copied to clipboard.')}catch{setCopyStatus('Could not copy automatically. Select the key and copy it manually.')}}
  function edit(c){setForm({...c,models:c.models.join(', ')});setEditing(true);setNewKey('')}
  return <section className="card">
    <h2>Gateway clients</h2>
    <p>Create scoped clients and manage their model access and limits.</p>
    {error && <p className="error" role="alert">{error}</p>}
    {newKey && <div><strong>Copy this key now. It will not be shown again.</strong><p><code>{newKey}</code></p><button type="button" onClick={copyKey}>Copy key</button> <button type="button" onClick={()=>{setNewKey('');setCopyStatus('')}}>Dismiss key</button><p role="status">{copyStatus}</p></div>}
    {clients && clients.length>0 && <div className="benchmark-table" role="region" aria-label="Gateway clients" tabIndex="0"><table><thead><tr><th>Client</th><th>Allowed models</th><th>Requests/min</th><th>Concurrent</th><th>Actions</th></tr></thead><tbody>{clients.map(c=><tr key={c.id}><th scope="row">{c.id}</th><td>{c.models.join(', ')}</td><td>{c.requestsPerMinute}</td><td>{c.maxConcurrent}</td><td><button disabled={busy} onClick={()=>edit(c)}>Edit</button> <button disabled={busy} onClick={()=>action(c,true)}>Rotate</button> <button disabled={busy} onClick={()=>action(c,false)}>Revoke</button></td></tr>)}</tbody></table></div>}
    {clients?.length===0 && <p>No clients configured.</p>}
    <details open={editing}><summary>{editing?'Edit client':'Create client'}</summary>
      <form onSubmit={save}><fieldset disabled={busy}>
        <label>Client ID<input value={form.id} disabled={editing} onChange={e=>setForm({...form,id:e.target.value})} pattern="[a-z0-9]([-a-z0-9]*[a-z0-9])?" maxLength="64" required/></label>
        <label>Allowed model IDs or aliases, comma separated<input value={form.models} onChange={e=>setForm({...form,models:e.target.value})} required/></label>
        <div className="form-grid">{limits.map(([key,label,max])=><label key={key}>{label}<input type="number" min="1" max={max} required value={form[key]} onChange={e=>setForm({...form,[key]:e.target.value})}/></label>)}</div>
        <button className="primary">{editing?'Save changes':'Create client'}</button>{editing && <button type="button" onClick={()=>{setForm(defaults);setEditing(false)}}>Cancel</button>}
      </fieldset></form>
    </details>
    <p className="hint">Rate limits, concurrency and counters are local to one platform process. Saving a client change resets gateway limits and counters; active requests can finish.</p>
  </section>;
}
