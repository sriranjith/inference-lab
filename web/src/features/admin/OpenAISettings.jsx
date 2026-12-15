import React, {useEffect, useState} from 'react';
import {api} from '../../api/client';

export function OpenAISettings({busy, perform}) {
  const [settings, setSettings] = useState(undefined);
  const [allowPublic, setAllowPublic] = useState(false);

  function applySettings(data) {
    setSettings(data);
    setAllowPublic(data.allowPublic);
  }

  useEffect(() => {
    const controller = new AbortController();
    api.openAISettings(controller.signal).then(
      data => { if (!controller.signal.aborted) applySettings(data); },
      () => { if (!controller.signal.aborted) setSettings(null); },
    );
    return () => controller.abort();
  }, []);

  function save(event) {
    event.preventDefault();
    const form = event.currentTarget;
    const apiKey = new FormData(form).get('apiKey').trim();
    perform(() => api.saveOpenAISettings({apiKey: apiKey || undefined, allowPublic}), data => {
      form.reset();
      applySettings(data);
    });
  }

  function remove(event) {
    const form = event.currentTarget.form;
    if (!window.confirm('Remove the OpenAI API key? All OpenAI models will become unavailable.')) return;
    perform(api.removeOpenAIKey, data => {
      form.reset();
      applySettings(data);
    });
  }

  return <section className="card settings-card">
    <h2>OpenAI settings</h2>
    {settings === undefined && <p role="status">Loading settings…</p>}
    {settings === null && <p role="status">OpenAI settings are unavailable.</p>}
    {settings && <form onSubmit={save}>
      <p role="status">{settings.configured ? 'API key configured' : 'Add an API key to enable OpenAI models.'}</p>
      <label>{settings.configured ? 'Replace API key' : 'API key'}
        <input type="password" name="apiKey" autoComplete="new-password" maxLength={512}
          required={!settings.configured} disabled={busy}/>
      </label>
      <label className="benchmark-checkbox">
        <input type="checkbox" checked={allowPublic} onChange={event => setAllowPublic(event.target.checked)}
          disabled={busy}/>
        Allow OpenAI models in the public demo
      </label>
      {allowPublic && <p className="hint">Public demo requests use this API key and count toward its usage.</p>}
      <div className="panel-actions">
        {settings.configured && <button type="button" onClick={remove} disabled={busy}>Remove key</button>}
        <button className="button-primary" disabled={busy}>Save settings</button>
      </div>
    </form>}
  </section>;
}
