import React, {useEffect, useRef, useState} from 'react';

const modelFields = [
  ['name', 'Display name'],
  ['repository', 'Hugging Face repository'],
  ['quantization', 'Quantization'],
  ['description', 'Description'],
];

function ModelFields({value, onChange, registering = false, external = false}) {
  const fields = external
    ? modelFields.filter(([key]) => key === 'name' || key === 'description')
    : [...modelFields];
  if (registering) {
    fields.unshift(['id', 'Model ID']);
    if (external) fields.splice(2, 0, ['openAIModel', 'OpenAI model ID']);
  }
  return <div className="form-grid">
    {fields.map(([key, label]) => <label key={key}>
      {label}{key === 'description' && registering ? ' (optional)' : ''}
      <input required={key !== 'description'} value={value[key] ?? ''}
        onChange={event => onChange({...value, [key]: event.target.value})}/>
    </label>)}
  </div>;
}

function FormActions({onCancel, label, pending, busy, disabled}) {
  return <div className="panel-actions">
    <button type="button" onClick={onCancel} disabled={busy}>Cancel</button>
    <button className="button-primary" disabled={busy || disabled}>{busy ? pending : label}</button>
  </div>;
}

export function RegisterForm({onSubmit, onCancel, busy}) {
  const [model, setModel] = useState({runtime: 'llama-cpp', quantization: 'Q4_K_M'});
  const [external, setExternal] = useState(false);
  function submit(event) {
    event.preventDefault();
    const {id, name, description, openAIModel, repository, runtime, quantization} = model;
    onSubmit(external
      ? {id, name, description, openAIModel: openAIModel?.trim()}
      : {id, name, description, repository, runtime, quantization});
  }
  return <section className="card registration">
    <div className="section-heading">
      <div><h2>Register a model</h2></div>
      <button className="quiet" aria-label="Close registration form" onClick={onCancel} disabled={busy}>×</button>
    </div>
    <form onSubmit={submit}>
      <label>Serving source
        <select value={external ? 'openai' : 'cluster'} onChange={event => setExternal(event.target.value === 'openai')}>
          <option value="cluster">Cluster deployment</option>
          <option value="openai">OpenAI API</option>
        </select>
      </label>
      {!external && <label>Artifact format
        <select value={model.runtime} onChange={event => {
          const runtime = event.target.value;
          setModel({...model, runtime, quantization: runtime === 'vllm' ? 'FP32' : 'Q4_K_M'});
        }}>
          <option value="llama-cpp">GGUF</option>
          <option value="vllm">Hugging Face snapshot</option>
        </select>
      </label>}
      <ModelFields value={model} onChange={setModel} external={external} registering/>
      <button className="primary" disabled={busy}>{busy ? 'Registering…' : 'Register model'}</button>
    </form>
  </section>;
}

export function EditForm({item, onSubmit, onCancel, busy, active}) {
  const external = Boolean(item.model.openAIModel);
  const [model, setModel] = useState(() => {
    const {name, description, repository, quantization} = item.model;
    return external ? {name, description} : {name, description, repository, quantization};
  });
  const form = useRef(null);

  useEffect(() => {
    if (!active) return;
    form.current.focus({preventScroll: true});
    form.current.scrollIntoView({block: 'nearest'});
  }, [active]);

  return <form ref={form} tabIndex={-1} className="action-panel"
    onSubmit={event => { event.preventDefault(); onSubmit(model); }}>
    <h3>Edit model metadata</h3>
    {!external && <p>Stop the deployment and delete the artifact before changing the source or quantization.</p>}
    <ModelFields value={model} onChange={setModel} external={external}/>
    <FormActions onCancel={onCancel} label="Save changes" pending="Saving…" busy={busy}/>
  </form>;
}

export function PrepareForm({item, onSubmit, onCancel, busy}) {
  const [revision, setRevision] = useState(item.artifactSpec?.revision || 'main');
  const [filename, setFilename] = useState(item.artifactSpec?.filename || '');
  const retry = item.artifactStatus === 'FAILED';
  const snapshot = item.model.runtime === 'vllm';
  return <form className="action-panel"
    onSubmit={event => { event.preventDefault(); onSubmit({revision, filename}); }}>
    <h3>{retry ? 'Retry preparation' : 'Prepare artifact'}</h3>
    <p>{retry ? 'Retry uses the original immutable source.' : 'Preparation downloads and validates model files.'}</p>
    <div className="action-fields">
      <label>Revision
        <input required value={revision} readOnly={retry} onChange={event => setRevision(event.target.value)}/>
      </label>
      {!snapshot && <label className="grow">Exact GGUF filename
        <input required value={filename} readOnly={retry} placeholder="model-q4_k_m.gguf"
          onChange={event => setFilename(event.target.value)}/>
      </label>}
    </div>
    <FormActions onCancel={onCancel} label={retry ? 'Retry' : 'Start preparation'} pending="Starting…" busy={busy}/>
  </form>;
}

const vllmFields = [
  ['maxModelLen', 'Maximum context tokens', 128, 32768, 512],
  ['maxNumSeqs', 'Maximum sequences', 1, 64, 1],
  ['kvCacheMiB', 'KV cache (MiB)', 16, 8192, 64],
  ['ompThreads', 'CPU threads', 1, 32, 1],
];

export function DeploymentForm({item, profiles, editing, onSubmit, onCancel, busy}) {
  const spec = item.deploymentSpec;
  const format = item.artifactSpec?.format || 'gguf';
  const compatible = (profiles || []).filter(profile => profile.artifactFormat === format);
  const defaultProfile = compatible.find(profile => profile.runtime === item.model.runtime);
  const [profileChoice, setProfileChoice] = useState(null);
  const [resources, setResources] = useState({});
  const [vllm, setVllm] = useState(spec?.vllm || {});

  const profileId = profileChoice ?? defaultProfile?.id ?? '';
  const profile = compatible.find(candidate => candidate.id === profileId);
  const runtime = editing ? spec?.runtime : profile?.runtime;
  const cpu = resources.cpu ?? spec?.resources?.cpu ?? profile?.defaultCPU ?? '1';
  const memory = resources.memory ?? spec?.resources?.memory ?? profile?.defaultMemory ?? '1Gi';
  const replicas = resources.replicas ?? spec?.replicas ?? 1;

  function submit(event) {
    event.preventDefault();
    if (!editing && !profile) return;
    const body = {cpu, memory, replicas: Number(replicas)};
    if (!editing) body.profileId = profileId;
    if (runtime === 'vllm') {
      body.vllm = {dtype: vllm.dtype ?? 'float32'};
      for (const [key, , , , fallback] of vllmFields) {
        body.vllm[key] = Number(vllm[key] ?? fallback);
      }
    }
    onSubmit(body);
  }

  return <form className="action-panel" onSubmit={submit}>
    <h3>{editing ? 'Update deployment' : 'Deploy model'}</h3>
    <p>{editing ? 'Updating replaces the serving Pods and causes downtime.' : 'Choose a serving profile for the prepared artifact.'}</p>
    {!editing && <label>Runtime profile
      <select required value={profileId} onChange={event => {
        setProfileChoice(event.target.value);
        setResources({replicas: resources.replicas});
      }}>
        <option value="">{profiles == null ? 'Runtime profiles unavailable' : 'Select a runtime profile'}</option>
        {compatible.map(profile => <option key={profile.id} value={profile.id}>{profile.name} · {profile.version}</option>)}
      </select>
    </label>}
    {!editing && profile && <p className="hint">Image {profile.image}
      {runtime === 'sglang' && ' · Build and load the local SGLang image first.'}
    </p>}
    <div className="action-fields">
      <label>CPU
        <input required value={cpu} onChange={event => setResources({...resources, cpu: event.target.value})}/>
      </label>
      <label>Memory
        <input required value={memory} onChange={event => setResources({...resources, memory: event.target.value})}/>
      </label>
      <label>Replicas
        <input type="number" min="1" max="3" required value={replicas}
          onChange={event => setResources({...resources, replicas: event.target.value})}/>
      </label>
    </div>
    {runtime === 'vllm' && <>
      <p className="hint">BF16 depends on CPU support. Larger contexts and caches require more memory.</p>
      <div className="form-grid">
        <label>Dtype
          <select value={vllm.dtype ?? 'float32'} onChange={event => setVllm({...vllm, dtype: event.target.value})}>
            <option value="float32">float32</option>
            <option value="bfloat16">bfloat16</option>
          </select>
        </label>
        {vllmFields.map(([key, label, min, max, fallback]) => <label key={key}>{label}
          <input type="number" required min={min} max={max} value={vllm[key] ?? fallback}
            onChange={event => setVllm({...vllm, [key]: event.target.value})}/>
        </label>)}
      </div>
    </>}
    <FormActions onCancel={onCancel} label={editing ? 'Save deployment' : 'Deploy model'}
      pending="Saving…" busy={busy} disabled={!editing && !profile}/>
  </form>;
}
