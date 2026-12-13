import React, {useState} from 'react';
import {createRoot} from 'react-dom/client';
import {Admin} from './admin/Admin';
import {Benchmarks} from './Benchmarks';
import {Playground} from './Playground';
import {useCatalog} from './useCatalog';

const pages = {
  playground: {name: 'Playground', title: 'Try a model', detail: 'Select a model and send a prompt.'},
  benchmarks: {name: 'Benchmarks', title: 'Benchmarks', detail: 'Measure streaming inference and explore latency, throughput and concurrency.'},
  admin: {name: 'Admin', title: 'Lab administration', detail: 'Register, prepare and deploy models from one place.'},
};

function App() {
  const [tab, setTab] = useState('playground');
  const [preferredModel, setPreferredModel] = useState('');
  const [prompt, setPrompt] = useState('Explain Kubernetes reconciliation simply.');
  const [error, setError] = useState('');
  const [editRequest, setEditRequest] = useState(null);
  const [registering, setRegistering] = useState(false);
  const catalog = useCatalog();

  const models = (catalog.items || []).filter(item => item.status === 'READY');
  const selectedModel = models.find(item => item.model.id === preferredModel) || models[0];
  const selection = {
    models,
    selected: selectedModel?.model.id || '',
    onChange: setPreferredModel,
    available: catalog.items !== null && !catalog.error,
    loading: catalog.items === null && !catalog.error,
  };
  const demand = {selection, prompt, setPrompt, onError: setError};
  const isAdmin = tab === 'admin';
  const toggleRegister = () => setRegistering(open => !open);
  const page = pages[tab];

  return <>
    <header>
      <div><span className="brand" aria-hidden="true">✳</span><strong>GenAI Platform</strong><small>LOCAL LAB</small></div>
      <nav aria-label="Main navigation">
        {Object.entries(pages).map(([key, page]) =>
          <button key={key} className={tab === key ? 'active' : undefined}
            aria-current={tab === key ? 'page' : undefined} onClick={() => setTab(key)}>{page.name}</button>)}
      </nav>
    </header>
    <main>
      <div className="heading">
        <div><h1>{page.title}</h1><p>{page.detail}</p></div>
        {isAdmin ? <button className="primary top-action" onClick={toggleRegister}>
          {registering ? 'Close form' : '+ Register model'}
        </button> : null}
      </div>
      {catalog.error && <div className="error" role="status">Model catalog unavailable. {
        catalog.items ? 'Showing the last known model data.' : 'Retrying automatically.'
      }</div>}
      {error && <div className="error" role="alert">{error}
        <button aria-label="Dismiss error" onClick={() => setError('')}>×</button>
      </div>}
      <div hidden={tab !== 'playground'}>
        <Playground {...demand} selectedModel={selectedModel} onAdmin={() => setTab('admin')}
          onEdit={item => { setEditRequest({...item}); setTab('admin'); }}/>
      </div>
      <div hidden={tab !== 'benchmarks'}>
        <Benchmarks selection={selection} onError={setError} active={tab === 'benchmarks'}/>
      </div>
      <div hidden={!isAdmin}>
        <Admin active={isAdmin} catalog={catalog} registering={registering}
          onRegisterChange={setRegistering} editRequest={editRequest} onError={setError}/>
      </div>
    </main>
    <footer>GenAI Platform · Local inference lab</footer>
  </>;
}

createRoot(document.getElementById('root')).render(<App/>);
