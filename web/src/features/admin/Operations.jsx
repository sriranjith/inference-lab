import React from 'react';

import {Badge} from '../../components/Badge';

function Workloads({items}) {
  return <ul className="engine-workloads">
    {items.map(item => <li key={item.model.id}>
      <div className="engine-workload">
        <span>{item.model.name}</span>
        <Badge value={item.status}/>
      </div>
      {item.status === 'FAILED' && item.deploymentMessage &&
        <p className="engine-failure">{item.deploymentMessage}</p>}
    </li>)}
  </ul>;
}

export function RuntimeStatus({profiles, items, catalogAvailable}) {
  const deployments = items.filter(item => item.deploymentSpec);
  const profileIDs = new Set(profiles?.map(profile => profile.id));
  const unassigned = deployments.filter(item => !profileIDs.has(item.deploymentSpec.runtimeProfile?.id));
  const partial = items.some(item => item.status === 'UNKNOWN');

  return <section className="operations-section" aria-labelledby="runtime-heading">
    <div className="list-heading">
      <h2 id="runtime-heading">Serving engines</h2>
      {catalogAvailable && <span className="refresh-note">Refreshes every 5 seconds</span>}
    </div>
    {profiles === undefined && <p>Loading runtime profiles…</p>}
    {profiles === null && <p role="status">Runtime profiles unavailable.</p>}
    {profiles?.length === 0 && <p>No runtime profiles configured.</p>}
    {!catalogAvailable && <p role="status">Waiting for model deployment status.</p>}
    {catalogAvailable && partial && <p role="status">Some deployment statuses are unavailable.</p>}
    <div className="operations-grid">
      {profiles?.map(profile => {
        const workloads = deployments.filter(item => item.deploymentSpec.runtimeProfile?.id === profile.id);
        const ready = workloads.filter(item => item.status === 'READY').length;
        return <article className="card engine-card" key={profile.id}>
          <div className="engine-heading">
            <div><h3>{profile.name}</h3><span className="engine-version">Version {profile.version}</span></div>
            {profile.status === 'experimental' && <span className="badge badge-deploying">Experimental</span>}
          </div>
          {catalogAvailable && (workloads.length > 0
            ? <><p className="engine-count"><strong>{ready} / {workloads.length}</strong> deployments ready</p><Workloads items={workloads}/></>
            : <p className="engine-count">{partial ? 'No confirmed deployments' : 'No deployments'}</p>)}
          <details className="engine-details">
            <summary>Profile details</summary>
            <dl className="detail-list">
              <dt>Profile ID</dt><dd>{profile.id}</dd>
              <dt>Artifact format</dt><dd>{profile.artifactFormat}</dd>
              <dt>Platform</dt><dd>{profile.os}/{profile.architecture} · {profile.accelerator}</dd>
              <dt>Default requests</dt><dd>{profile.defaultCPU} CPU · {profile.defaultMemory} memory</dd>
              <dt>Image</dt><dd>{profile.image}</dd>
            </dl>
          </details>
        </article>;
      })}
      {catalogAvailable && Array.isArray(profiles) && unassigned.length > 0 &&
        <article className="card engine-card">
          <h3>Other deployments</h3>
          <Workloads items={unassigned}/>
        </article>}
    </div>
  </section>;
}

function Reservation({label, requested, total, free, unit, scale, decimals}) {
  const quantity = value => (value / scale).toFixed(decimals);
  const percent = total > 0 ? Math.round(100 * requested / total) : null;

  return <div className="reservation">
    <div className="reservation-heading">
      <strong>{label}</strong>
      <span>{quantity(requested)} / {quantity(total)} {unit}</span>
    </div>
    {percent !== null && <meter
      min={0} max={100} value={Math.min(percent, 100)}
      className={percent >= 90 ? 'near-capacity' : ''}
      aria-label={label + ' reserved'} aria-valuetext={percent + '% reserved'}
    />}
    <div className="reservation-detail">
      <span>{quantity(free)} {unit} available</span>
      {percent !== null && <span>{percent}% reserved</span>}
    </div>
  </div>;
}

export function ClusterCapacity({capacity}) {
  return <section className="operations-section" aria-labelledby="capacity-heading">
    <div className="list-heading capacity-heading">
      <h2 id="capacity-heading">Cluster capacity</h2>
      <span>Pod resource reservations</span>
    </div>
    {capacity === undefined && <p>Loading node capacity…</p>}
    {capacity === null && <p role="status">Cluster capacity unavailable.</p>}
    {capacity?.nodes.length === 0 && <p>No cluster nodes found.</p>}
    <div className="operations-grid">
      {capacity?.nodes.map(node => <article className="card engine-card" key={node.name}>
        <div className="engine-heading">
          <h3>{node.name}</h3>
          <div className="node-badges">
            <Badge value={node.ready ? 'READY' : 'NOT_READY'}/>
            {node.unschedulable && <Badge value="CORDONED"/>}
          </div>
        </div>
        <Reservation label="CPU" requested={node.requestedMilliCPU} total={node.allocatableMilliCPU}
          free={node.availableMilliCPU} unit="cores" scale={1000} decimals={2}/>
        <Reservation label="Memory" requested={node.requestedMemoryBytes} total={node.allocatableMemoryBytes}
          free={node.availableMemoryBytes} unit="GiB" scale={2 ** 30} decimals={1}/>
      </article>)}
    </div>
  </section>;
}
