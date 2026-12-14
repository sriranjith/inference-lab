import React, {useEffect, useState} from 'react';
import {createRoot} from 'react-dom/client';
import {Admin} from './admin/Admin';
import {Benchmarks} from './Benchmarks';
import {GuideExperiments} from './GuideExperiments';
import {Playground} from './Playground';
import {useCatalog} from './useCatalog';

const pages = {
  playground: {name: 'Playground', detail: 'Send a prompt to a deployed model or gateway routing group.'},
  benchmarks: {name: 'Benchmarks', detail: 'Measure inference latency and throughput, then compare runs.'},
  admin: {name: 'Admin', title: 'Lab administration', detail: 'Manage models, serving infrastructure and gateway access.'},
};

const benchmarkSections = {run: 'Run benchmark', history: 'Run history', guide: 'Compare models', experiments: 'Guided experiments'};
const adminSections = {models: 'Models', operations: 'Operations', gateway: 'Gateway', kubernetes: 'Kubernetes', settings: 'Settings'};

function readLocation() {
  const [page, section] = window.location.hash.slice(1).split('/');
  return {
    tab: Object.hasOwn(pages, page) ? page : 'playground',
    adminSection: Object.hasOwn(adminSections, section) ? section : 'models',
    benchmarkSection: Object.hasOwn(benchmarkSections, section) ? section : 'run',
  };
}

function SectionNav({page, sections, current, label}) {
  return <nav className="subnav" aria-label={label}>
    {Object.entries(sections).map(([key, name]) =>
      <a key={key} href={'#' + page + '/' + key} aria-current={current === key ? 'page' : undefined}>{name}</a>)}
  </nav>;
}

function App() {
  const [{tab, adminSection, benchmarkSection}, setLocation] = useState(readLocation);
  const [preferredModel, setPreferredModel] = useState('');
  const [error, setError] = useState('');
  const [editRequest, setEditRequest] = useState(null);
  const [registering, setRegistering] = useState(false);
  const catalog = useCatalog();

  useEffect(() => {
    const sync = () => {
      setLocation(readLocation());
      setError('');
      window.scrollTo(0, 0);
    };
    window.addEventListener('hashchange', sync);
    return () => window.removeEventListener('hashchange', sync);
  }, []);

  const models = (catalog.items || []).filter(item => item.status === 'READY' || item.status === 'SUSPENDED' || (item.dynamicLoading && item.status === 'DEPLOYING'));
  const selectedModel = models.find(item => item.model.id === preferredModel) || models[0];
  const selection = {
    models,
    selected: selectedModel?.model.id || '',
    onChange: setPreferredModel,
    available: catalog.items !== null && !catalog.error,
    loading: catalog.items === null && !catalog.error,
  };
  const isAdmin = tab === 'admin';
  const isBenchmark = tab === 'benchmarks';
  const toggleRegister = () => setRegistering(open => !open);
  const page = pages[tab];

  return <>
    <header className="app-header">
      <a className="product" href="#playground"><span className="brand" aria-hidden="true">✳</span><strong>GenAI Platform</strong></a>
      <nav className="primary-nav" aria-label="Main navigation">
        {Object.entries(pages).map(([key, page]) =>
          <a key={key} href={'#' + key} aria-current={tab === key ? 'page' : undefined}>{page.name}</a>)}
      </nav>
      <span className="environment">Local lab</span>
    </header>
    <main>
      <div className="heading">
        <div><h1>{page.title || page.name}</h1><p>{page.detail}</p></div>
        {isAdmin && adminSection === 'models' && !registering ? <button className="primary top-action" onClick={toggleRegister}>
          + Register model
        </button> : null}
      </div>
      {catalog.error && <div className="error" role="status">Model catalog unavailable. {
        catalog.items ? 'Showing the last known model data.' : 'Retrying automatically.'
      }</div>}
      {error && <div className="error" role="alert">{error}
        <button aria-label="Dismiss error" onClick={() => setError('')}>×</button>
      </div>}
      <div hidden={tab !== 'playground'}>
        <Playground active={tab === 'playground'} selection={selection} selectedModel={selectedModel}
          onEdit={item => { setEditRequest({...item}); setRegistering(false); window.location.hash = 'admin/models'; }}/>
      </div>
      <div hidden={!isBenchmark}>
        {isBenchmark && <SectionNav page="benchmarks" sections={benchmarkSections} current={benchmarkSection} label="Benchmark sections"/>}
        {isBenchmark && benchmarkSection === 'guide' && <GuideExperiments selection={selection} onError={setError}/>}
        <Benchmarks selection={selection} active={isBenchmark} section={benchmarkSection}/>
      </div>
      <div hidden={!isAdmin}>
        {isAdmin && <SectionNav page="admin" sections={adminSections} current={adminSection} label="Administration sections"/>}
        <Admin active={isAdmin} section={adminSection} catalog={catalog} registering={registering}
          onRegisterChange={setRegistering} editRequest={editRequest} onError={setError}/>
      </div>
    </main>
  </>;
}

createRoot(document.getElementById('root')).render(<App/>);
