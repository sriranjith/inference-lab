import React from 'react';

export function ModelDetails({item, onEdit}) {
  const {model} = item;

  return <details className="model-details">
    <summary>Model details</summary>
    {model.description && <p>{model.description}</p>}
    <dl className="detail-list">
      <dt>Model ID</dt><dd>{model.id}</dd>
    </dl>
    <button type="button" onClick={onEdit}>Edit metadata in Admin</button>
  </details>;
}

