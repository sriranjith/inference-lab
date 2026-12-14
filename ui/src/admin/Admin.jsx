import React, {useEffect, useRef, useState} from 'react';
import {api, modelRequest} from '../api';
import {refreshInterval} from '../useCatalog';
import {DeploymentForm, EditForm, PrepareForm, RegisterForm} from './Forms';
import {ModelCard} from './ModelCard';
import {OpenAISettings} from './OpenAISettings';
import {ClusterCapacity, RuntimeStatus} from './Operations';
import {Kubernetes} from './Kubernetes';
import {Gateway} from './Gateway';

function useOperations(active) {
  const [profiles, setProfiles] = useState();
  const [capacity, setCapacity] = useState();

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    const {signal} = controller;
    let pending = false;

    async function refreshCapacity() {
      if (pending) return;
      pending = true;
      try {
        const data = await api.capacity(signal);
        if (!signal.aborted) setCapacity(data);
      } catch {
        if (!signal.aborted) setCapacity(null);
      } finally {
        pending = false;
      }
    }

    api.profiles(signal).then(
      data => { if (!signal.aborted) setProfiles(data); },
      () => { if (!signal.aborted) setProfiles(null); },
    );
    refreshCapacity();
    const timer = setInterval(refreshCapacity, refreshInterval);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [active]);

  return {profiles, capacity};
}

export function Admin({active, section, catalog, registering, onRegisterChange, editRequest, onError}) {
  const [operationsPage, setOperationsPage] = useState('engines');
  const {profiles, capacity} = useOperations(active && section === 'operations');
  const [action, setAction] = useState(null);
  const [busy, setBusy] = useState(false);
  const [metrics, setMetrics] = useState({});
  const inFlight = useRef(false);
  const items = catalog.items || [];
  const available = catalog.items !== null && !catalog.error;

  useEffect(() => {
    if (editRequest) setAction({id: editRequest.model.id, type: 'edit'});
  }, [editRequest]);

  async function perform(run, onSuccess, refreshCatalog = true) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    onError('');
    try {
      const result = await run();
      onSuccess?.(result);
      if (refreshCatalog) await catalog.refresh();
    } catch (error) {
      onError(error.message);
    } finally {
      setBusy(false);
      inFlight.current = false;
    }
  }

  function chooseAction(item, type) {
    const {id, name} = item.model;
    if (type === 'metrics') {
      perform(() => modelRequest(id, '/metrics'),
        data => setMetrics(previous => ({...previous, [id]: data})), false);
      return;
    }

    if (type === 'delete' || type === 'delete-artifact' || type === 'stop') {
      if (type === 'delete' && !window.confirm('Delete ' + name + ' from the catalog? Benchmark history will be retained.')) return;
      if (type === 'delete-artifact' && !window.confirm('Delete the prepared files for ' + name + '?')) return;
      const resource = type === 'stop' ? '/deployment' : type === 'delete-artifact' ? '/artifact' : '';
      perform(() => modelRequest(id, resource, {method: 'DELETE'}), () => {
        if (type === 'delete' || type === 'stop') setAction(current => current?.id === id ? null : current);
        setMetrics(previous => {
          const next = {...previous};
          delete next[id];
          return next;
        });
      });
      return;
    }

    onError('');
    setAction({id, type});
  }

  function renderAction(item) {
    if (action?.id !== item.model.id) return null;
    const {type, id} = action;
    const props = {item, busy, onCancel: () => setAction(null)};
    const save = (path, method) => body =>
      perform(() => modelRequest(id, path, {method, body}), () => setAction(null));

    if (type === 'edit') return <EditForm {...props} active={active} onSubmit={save('', 'PATCH')}/>;
    if (type === 'prepare') return <PrepareForm {...props} onSubmit={save('/artifact/prepare', 'POST')}/>;
    const editing = type === 'configure';
    return <DeploymentForm key={type} {...props} profiles={profiles} editing={editing}
      onSubmit={save('/deployment', editing ? 'PATCH' : 'POST')}/>;
  }

  const counts = [
    ['Registered models', items.length],
    ['Artifacts ready', items.filter(item => item.artifactStatus === 'READY').length],
    ['Models ready', items.filter(item => item.status === 'READY').length],
  ];
  return <>
    {active && section === 'gateway' && <Gateway models={items} catalogAvailable={available}/>}
    {active && section === 'kubernetes' && <Kubernetes/>}
    {section === 'settings' && <OpenAISettings busy={busy} perform={perform}/>}
    {section === 'operations' && <>
      <nav className="subnav admin-subnav" aria-label="Operations pages">
        {[['engines', 'Serving engines'], ['capacity', 'Cluster capacity']].map(([id, label]) =>
          <button key={id} className={operationsPage === id ? 'selected' : ''} aria-current={operationsPage === id ? 'page' : undefined} onClick={() => setOperationsPage(id)}>{label}</button>)}
      </nav>
      {operationsPage === 'engines' ? <RuntimeStatus profiles={profiles} items={items} catalogAvailable={available}/> : <ClusterCapacity capacity={capacity}/>}
    </>}
    {section === 'models' && <>
    {registering ? <RegisterForm busy={busy} onCancel={() => onRegisterChange(false)}
      onSubmit={body => perform(() => api.register(body), () => onRegisterChange(false))}/> : <>
    <div className="overview">{counts.map(([label, count]) => <div key={label}>
      <span className="overview-value">{available ? count : '—'}</span>
      <span className="overview-label">{label}</span>
    </div>)}</div>
    <div className="list-heading">
      <div><h2>Registered models</h2><p>Artifact and deployment status update automatically.</p></div>
    </div>
    {catalog.items === null && !catalog.error && <div className="card empty-state" role="status">Loading models…</div>}
    {available && items.length === 0 && <div className="card empty-state">
      <strong>No models yet</strong>
      <p>Register a model to make it available for inference.</p>
    </div>}
    <div className="model-list">
      {items.map(item => <ModelCard key={item.model.id} item={item} metrics={metrics[item.model.id]}
        busy={busy} onAction={type => chooseAction(item, type)} onDynamicChange={body => perform(() => modelRequest(item.model.id, '/dynamic-loading', {method: 'PUT', body}))}>
        {renderAction(item)}
      </ModelCard>)}
    </div>
    </>}
    </>}
  </>;
}
