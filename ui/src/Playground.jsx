import React, {useState} from 'react';
import {streamCompletion} from './api';
import {ModelDetails} from './ModelDetails';
import {ModelSelect} from './ModelSelect';

export function Playground({selection, selectedModel, prompt, setPrompt, onAdmin, onEdit, onError}) {
  const [answer, setAnswer] = useState('');
  const [busy, setBusy] = useState(false);

  async function send(event) {
    event.preventDefault();
    if (!selection.available || !selectedModel || busy) return;
    onError('');
    setAnswer('');
    setBusy(true);
    try {
      await streamCompletion(selection.selected, prompt, content => setAnswer(previous => previous + content));
    } catch (error) {
      onError(error.message);
    } finally {
      setBusy(false);
    }
  }

  return <div className="grid">
    <section className="card">
      <h2>Playground</h2>
      <form onSubmit={send}>
        <ModelSelect {...selection}/>
        {selection.available && selection.models.length === 0 &&
          <div className="playground-empty">
            <p>Make a model available in Admin to start generating responses.</p>
            <button type="button" onClick={onAdmin}>Go to Admin</button>
          </div>}
        {selectedModel && <ModelDetails key={selectedModel.model.id} item={selectedModel}
          onEdit={() => onEdit(selectedModel)}/>}
        <label>Prompt
          <textarea value={prompt} onChange={event => setPrompt(event.target.value)} rows="6"/>
        </label>
        <button className="primary" disabled={!selection.available || !selectedModel || busy}>
          {busy ? 'Generating…' : 'Run inference →'}
        </button>
      </form>
    </section>
    <section className="card">
      <h2>Response</h2>
      <p>Tokens stream as they are generated.</p>
      <div className="response">{answer || 'Your model response will appear here.'}</div>
    </section>
  </div>;
}
