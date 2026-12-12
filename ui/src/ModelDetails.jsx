import React from 'react';

export function ModelDetails({item, onEdit}) {
  const {model, deploymentSpec} = item;

  return <details className="model-details">
    <summary>Model details</summary>
    {model.description && <p>{model.description}</p>}
    <dl className="detail-list">
      <dt>Model ID</dt><dd>{model.id}</dd>
      <dt>Source</dt><dd>{model.repository}</dd>
      {model.quantization && <><dt>Quantization</dt><dd>{model.quantization}</dd></>}
      {deploymentSpec?.runtime && <><dt>Serving runtime</dt><dd>{deploymentSpec.runtime}</dd></>}
    </dl>
    <button type="button" onClick={onEdit}>Edit metadata in Admin</button>
  </details>;
}

