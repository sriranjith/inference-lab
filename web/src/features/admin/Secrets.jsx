import React from 'react';
import {GatewayClients, GatewayUsage} from './Gateway';
import {OpenAISettings} from './OpenAISettings';

export function Secrets({busy, perform}) {
  return <div className="secrets-stack">
    <OpenAISettings busy={busy} perform={perform}/>
    <GatewayClients/>
    <GatewayUsage/>
  </div>;
}
