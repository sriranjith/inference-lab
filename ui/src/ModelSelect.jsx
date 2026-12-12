import React from 'react';

export function ModelSelect({models, selected, onChange, available, loading}) {
  return <label>Model
    <select value={selected} onChange={event => onChange(event.target.value)}
      disabled={!available || models.length === 0}>
      {models.length === 0 && <option value="" disabled>
        {loading ? 'Loading models…' : available ? 'No models ready' : 'Catalog unavailable'}
      </option>}
      {models.map(({model}) => <option key={model.id} value={model.id}>{model.name}</option>)}
    </select>
  </label>;
}
