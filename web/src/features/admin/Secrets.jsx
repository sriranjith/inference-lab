import React from 'react';
import {GatewayClients, GatewayUsage} from './Gateway';
import {OpenAISettings} from './OpenAISettings';

export function Secrets({busy, perform}) {
  return <>
    <OpenAISettings busy={busy} perform={perform}/>
    <GatewayClients/>
    <GatewayUsage/>
  </>;
}
