import React, {useEffect, useRef, useState} from 'react';
import {api, streamCompletion} from '../../api/client';
import {ModelDetails} from '../../components/ModelDetails';
import {ModelSelect} from '../../components/ModelSelect';
import {markdown} from '../../components/markdown';
import {refreshInterval} from '../../hooks/useCatalog';

export function Playground({active, selection, selectedModel, onEdit}) {
  const [prompt, setPrompt] = useState('Explain Kubernetes reconciliation simply.');
  const [answer, setAnswer] = useState('');
  const [status, setStatus] = useState('idle');
  const [error, setError] = useState('');
  const [copied, setCopied] = useState(false);
  const [gatewayKey, setGatewayKey] = useState('');
  const [routing, setRouting] = useState(null);
  const [routes, setRoutes] = useState({});
  const [route, setRoute] = useState('');
  const request = useRef(null);
  const busy = status === 'running';
  const group = Object.hasOwn(routes, route) ? routes[route] : null;
  const target = route || selection.selected;
  const targetReady = selection.available && (route
    ? group?.targets.some(id => selection.models.some(({model}) => model.id === id))
    : Boolean(selectedModel));

  useEffect(() => () => request.current?.abort(), []);

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    let pending = false;
    async function refresh() {
      if (pending) return;
      pending = true;
      try {
        const data = await api.gatewayRoutes(controller.signal);
        if (!controller.signal.aborted) setRoutes(data ?? {});
      } catch {
        // Keep the last known routes when a refresh fails.
      } finally {
        pending = false;
      }
    }
    refresh();
    const timer = setInterval(refresh, refreshInterval);
    return () => {
      clearInterval(timer);
      controller.abort();
    };
  }, [active]);

  function changeTarget(event) {
    const value = event.target.value;
    if (value.startsWith('route:')) {
      setRoute(value.slice('route:'.length));
    } else {
      setRoute('');
      selection.onChange(value.slice('model:'.length));
    }
  }

  async function send(event) {
    event.preventDefault();
    if (!targetReady || !prompt.trim() || !gatewayKey.trim() || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setError('');
    setAnswer('');
    setRouting(null);
    setCopied(false);
    setStatus('running');
    try {
      await streamCompletion(target, prompt, content => setAnswer(previous => previous + content), gatewayKey.trim(), controller.signal, info => setRouting({...info, requested: target}));
      setStatus(controller.signal.aborted ? 'stopped' : 'complete');
    } catch (error) {
      if (controller.signal.aborted) {
        setStatus('stopped');
      } else {
        setError(error.message);
        setStatus('failed');
      }
    } finally {
      request.current = null;
    }
  }

  async function copyResponse() {
    try {
      await navigator.clipboard.writeText(answer);
      setCopied(true);
    } catch {
      setError('Couldn’t copy the response. Select the text to copy it manually.');
    }
  }

  const statusLabel = {running: 'Streaming', complete: 'Complete', stopped: 'Stopped', failed: 'Failed'}[status];
  const emptyMessage = {
    idle: 'Run a prompt to see the model’s response here.',
    running: 'Waiting for the first token…',
    stopped: 'Stopped before the model returned any text.',
    complete: 'The model returned no text.',
    failed: 'The request ended before the model returned any text.',
  }[status];

  return <div className="grid playground-grid">
    <section className="card" aria-labelledby="request-heading">
      <h2 id="request-heading">Request</h2>
      <form onSubmit={send}>
        <fieldset className="benchmark-fields" disabled={busy}>
          {route || Object.keys(routes).length > 0 ? <label>Inference target
            <select value={target ? (route ? 'route:' : 'model:') + target : ''} onChange={changeTarget}
              disabled={!selection.available}>
              {!target && <option value="" disabled>Choose a model or routing group</option>}
              {selection.models.length > 0 && <optgroup label="Models">
                {selection.models.map(({model, status}) => <option key={model.id} value={'model:' + model.id}>
                  {model.name}{status === 'SUSPENDED' ? ' (loads on request)' : status === 'DEPLOYING' ? ' (loading)' : ''}
                </option>)}
              </optgroup>}
              <optgroup label="Routing groups">
                {route && !group && <option value={'route:' + route}>{route} (unavailable)</option>}
                {Object.keys(routes).map(id => <option key={id} value={'route:' + id}>{id}</option>)}
              </optgroup>
            </select>
          </label> : <ModelSelect {...selection}/>}
          {route && selection.available && !targetReady && <p className="hint">This routing group has no ready targets. Choose another group or use a model directly.</p>}
          {selection.available && selection.models.length === 0 && <div className="playground-empty">
            <p>No models are ready for inference.</p>
            <a href="#admin/models">Manage models</a>
          </div>}
          {!route && selectedModel && <ModelDetails key={selectedModel.model.id} item={selectedModel}
            onEdit={() => onEdit(selectedModel)}/>}
          <label>Gateway client key
            <input type="password" autoComplete="off" value={gatewayKey} onChange={event => setGatewayKey(event.target.value)}
              aria-describedby="gateway-key-help" required/>
          </label>
          <p className="hint" id="gateway-key-help">Use a key authorized for this target. The key is kept in this tab until you reload or close it.</p>
          <label>Prompt
            <textarea value={prompt} onChange={event => setPrompt(event.target.value)} rows="5" required/>
          </label>
        </fieldset>
        <div className="request-actions">
          <button className="primary" disabled={!targetReady || !prompt.trim() || !gatewayKey.trim() || busy}>
            {busy ? 'Generating…' : 'Run inference'}
          </button>
          {busy && <button type="button" onClick={() => request.current?.abort()}>Stop generation</button>}
        </div>
      </form>
    </section>
    <section className="card response-card" aria-labelledby="response-heading">
      <div className="response-header">
        <h2 id="response-heading">Response</h2>
        {answer && !busy && <button onClick={copyResponse}>{copied ? 'Copied' : 'Copy response'}</button>}
      </div>
      <div className="response-status" role="status">
        {statusLabel && <span className={'response-state response-' + status}>{statusLabel}</span>}
      </div>
      {routing && <p className="hint">{routing.route ? <>Route <strong>{routing.route}</strong> · Selected model <strong>{routing.target || 'Unavailable'}</strong>{routing.signal && <> · Routing signal {routing.signal}</>}</> : <>Requested model <strong>{routing.requested}</strong></>}</p>}
      {error && <p className="error" role="alert">{error}</p>}
      {answer && status === 'complete' ?
        <div className="response rich-answer" dangerouslySetInnerHTML={{__html: markdown.render(answer)}}/> :
        <div className={answer ? 'response' : 'response response-empty'} aria-busy={busy}>{answer || emptyMessage}</div>}
    </section>
  </div>;
}
