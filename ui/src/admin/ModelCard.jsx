import React from 'react';
import {Badge} from '../Badge';

const artifactDetails = {
  REGISTERED: 'Prepare before deploying',
  PREPARING: 'Download and validation in progress',
  FAILED: 'Preparation needs attention',
};
const deploymentDetails = {
  READY: 'Available for inference',
  NOT_DEPLOYED: 'No serving workload',
  DEPLOYING: 'Waiting for model server',
};
const metricsLabels = [
  ['Running', 'requestsRunning'],
  ['Waiting', 'requestsWaiting'],
  ['KV cache', 'kvCacheUsage'],
  ['Prompt tokens', 'promptTokens'],
  ['Output tokens', 'generationTokens'],
];

function Metrics({metrics}) {
  return <div className="metrics-panel">
    <strong>vLLM runtime · one selected replica</strong>
    <div className="metrics-grid">
      {metricsLabels.map(([label, key]) => {
        const value = metrics.values[key];
        const display = key === 'kvCacheUsage' && value != null ? (value * 100).toFixed(1) + '%' : value;
        return <span key={key}>{label} <b>{display ?? 'Unavailable'}</b></span>;
      })}
    </div>
    <span className="hint">{metrics.source} · {metrics.timestamp}</span>
  </div>;
}

function Failure({title, message}) {
  return <div className="failure" role="status"><strong>{title}</strong><span>{message}</span></div>;
}

export function ModelCard({item, metrics, busy, onAction, children}) {
  const {model, status, artifactStatus, artifact, artifactSpec, deploymentSpec, deploymentMessage} = item;
  if (model.openAIModel) {
    return <article className="model-card">
      <div className="model-top">
        <div className="model-identity">
          <span className="model-icon" aria-hidden="true">◇</span>
          <div>
            <h2>{model.name}</h2>
            <div className="model-id">{model.id} · OpenAI API · {model.openAIModel}</div>
          </div>
        </div>
        <div className="model-actions">
          <Badge value={status}/>
          <button disabled={busy} onClick={() => onAction('edit')}>Edit metadata</button>
          <button disabled={busy} onClick={() => onAction('delete')}>Delete model</button>
        </div>
      </div>
      {status === 'NOT_READY' && <p className="hint">Add an API key in OpenAI settings.</p>}
      {children}
    </article>;
  }
  const deployed = ['READY', 'DEPLOYING', 'NOT_READY', 'FAILED'].includes(status);
  const notDeployed = status === 'NOT_DEPLOYED';
  const canPrepare = ['REGISTERED', 'FAILED'].includes(artifactStatus);
  const readyArtifact = artifactStatus === 'READY';
  const runtime = deploymentSpec?.runtime;
  const resources = deploymentSpec?.resources;
  const servingDetails = [
    status === 'NOT_READY' ? deploymentMessage : deploymentDetails[status],
    deploymentSpec?.runtimeProfile?.id,
    resources && (resources.cpu + ' CPU / ' + resources.memory),
    runtime === 'vllm' && deploymentSpec?.vllm?.dtype,
  ].filter(Boolean).join(' · ');

  return <article className="model-card">
    <div className="model-top">
      <div className="model-identity">
        <span className="model-icon" aria-hidden="true">◇</span>
        <div>
          <h2>{model.name}</h2>
          <div className="model-id">{model.id} · {model.quantization} · {
            artifactSpec?.format === 'huggingface-snapshot' || model.runtime === 'vllm' ? 'Hugging Face snapshot' : 'GGUF'
          }</div>
        </div>
      </div>
      <div className="model-actions">
        <button disabled={busy} onClick={() => onAction('edit')}>Edit metadata</button>
        <button disabled={busy} onClick={() => onAction('delete')}>Delete model</button>
        {canPrepare && <button disabled={busy} onClick={() => onAction('prepare')}>
          {artifactStatus === 'FAILED' ? 'Retry preparation' : 'Prepare'}
        </button>}
        {notDeployed && (readyArtifact || artifactStatus === 'FAILED') &&
          <button disabled={busy} onClick={() => onAction('delete-artifact')}>Delete artifact</button>}
        {notDeployed && <button className="button-primary" disabled={busy || !readyArtifact}
          title={readyArtifact ? undefined : 'Prepare the artifact first'} onClick={() => onAction('deploy')}>Deploy</button>}
        {deployed && <button disabled={busy} onClick={() => onAction('configure')}>Configure</button>}
        {runtime === 'vllm' && status === 'READY' &&
          <button disabled={busy} onClick={() => onAction('metrics')}>Runtime metrics</button>}
        {deployed && <button disabled={busy} onClick={() => onAction('stop')}>Stop</button>}
      </div>
    </div>
    <div className="status-grid">
      <div className="status-cell">
        <span className="status-label">Artifact</span>
        <Badge value={artifactStatus}/>
        <span className="status-detail">{readyArtifact && artifact?.sizeBytes
          ? (artifact.sizeBytes / 1000000).toFixed(0) + ' MB · prepared'
          : artifactDetails[artifactStatus]}</span>
      </div>
      <div className="status-cell">
        <span className="status-label">Deployment</span>
        <Badge value={status}/>
        <span className="status-detail">{servingDetails}</span>
      </div>
      <div className="status-cell source-cell">
        <span className="status-label">Source</span>
        <span className="source-name" title={model.repository}>{model.repository}</span>
        {artifact?.resolvedRevision && <span className="status-detail">Revision {artifact.resolvedRevision.slice(0, 12)}</span>}
      </div>
    </div>
    {metrics && runtime === 'vllm' && status === 'READY' && <Metrics metrics={metrics}/>}
    {status === 'FAILED' && deploymentMessage && <Failure title="Deployment needs attention" message={deploymentMessage}/>}
    {artifactStatus === 'FAILED' && artifact?.message && <Failure title="Preparation failed" message={artifact.message}/>}
    {children}
  </article>;
}
