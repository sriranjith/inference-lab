import React from 'react';

const labels = {
  REGISTERED: 'Not prepared',
  PREPARING: 'Preparing',
  READY: 'Ready',
  FAILED: 'Failed',
  UNKNOWN: 'Unknown',
  NOT_DEPLOYED: 'Not deployed',
  DEPLOYING: 'Deploying',
  STOPPING: 'Stopping',
  DELETING: 'Deleting',
  NOT_READY: 'Not ready',
  CORDONED: 'Unschedulable',
  SUSPENDED: 'Unloaded',
};

export function Badge({value = 'UNKNOWN'}) {
  return <span className={'badge badge-' + value.toLowerCase()}>
    <span className="dot" aria-hidden="true"/>{labels[value] || value}
  </span>;
}

