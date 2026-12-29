import { createRoot } from 'react-dom/client';
import { Icon, icons, type IconName } from './src/icons';
import { ProjectMark } from './src/project-look';
import { Face } from './src/face';
import { Select } from './src/select';
import { ThreadCard } from './src/thread-card';
import { PriorityMenu } from './src/ticket-marks';
import { RequestRow } from './src/project-parts';
import { StatusChip, statuses, statusEntry } from './src/status';
import { ToastSlot, notify } from './src/actions';
import { Sheet } from './src/layer';
import './src/project-page.css';
import './src/style.css';

const ticket = { id: '37', title: 'Save a walking route', status: 'todo', owner: 'Mae Hill', created_at: '2026-06-07T12:00:00Z', updated_at: '2026-06-08T12:00:00Z' };
const states = ['Rest', 'Hover', 'Press', 'Focus', 'Busy', 'Disabled'];
const buttons = { Main: '', Secondary: 'secondary', Quiet: 'quiet', Danger: 'danger' };

// The gallery only arranges the samples. The controls and their states use the app's styles.
function Gallery() {
  return <div style={{ padding: '40px 40px 64px', display: 'grid', gap: 16 }}>
    <style>{`
      * { animation: none !important; transition: none !important }
      .samples { display: flex; align-items: center; gap: 20px }
      .samples.workbench { min-height: 0; height: auto; margin: 0; padding: 0; outline: none; border: 0; background: none; display: flex; overflow: visible; box-shadow: none }
      .samples .ticket-lanes { margin: 0; padding: 0; overflow: visible; grid-auto-columns: 280px; gap: 20px }
      .samples.workbench .ticket-lanes > .ticket-lane { padding: 0; background: none }
      .samples .brand, .samples [data-part^="Icon/"] { display: flex }
      .samples .glyphs { display: grid; grid-template-columns: repeat(22, 16px); gap: 18px 26px }
      .samples .action-toast { width: 220px }
      .samples > strong { width: 100px; color: var(--muted) }
      .samples > div[data-part] { display: flex; width: 116px }
      .samples :is(.assignee-menu, .action-toast, dialog) { position: static; margin: 0; transform: none; translate: none }
    `}</style>
    <div className="samples"><span data-part="Logo"><span className="brand"/></span><h2 style={{ width: 194 }}>Factory UI</h2><span style={{ color: 'var(--muted)' }}>{document.documentElement.dataset.theme}</span></div>
    <div className="samples"><strong/> {states.map(state => <span style={{ width: 116 }} key={state}>{state}</span>)}</div>
    {Object.entries(buttons).map(([name, style]) => <div className="samples" key={name}><strong>{name}</strong>
      {states.map(state => <div key={state} data-part={`${name}/${state}`}><button className={style} disabled={state === 'Disabled'} aria-busy={state === 'Busy'}>{name === 'Danger' ? 'Remove' : name === 'Main' ? 'Save' : 'Cancel'}</button></div>)}
    </div>)}
    <div className="samples"><strong>Fields</strong>
      {['Rest', 'Focus', 'Disabled'].map(state => <span className="thread-form" key={state} data-part={`Field/${state}`}><input style={{ width: 180 }} readOnly value="River walk" disabled={state === 'Disabled'}/></span>)}
      <span data-part="Select"><Select listboxLabel="Project"><option>Atlas</option></Select></span>
      <span data-part="Segment"><span className="segments"><button aria-pressed>List</button><button>Board</button></span></span>
    </div>
    <div className="samples"><strong>Status</strong>{Object.keys(statuses).map(key => <span data-part={`Chip/${key}`} key={key}><StatusChip status={statusEntry(key as keyof typeof statuses)}/></span>)}</div>
    <div className="samples"><strong>Icons</strong><div className="glyphs">
      {(Object.keys(icons) as IconName[]).map(name => <span key={name} data-part={`Icon/${name}`}><Icon name={name}/></span>)}
    </div></div>
    <div className="samples"><strong>Faces</strong><span data-part="Person"><Face name="Mae Hill"/></span><span data-part="Agent"><Face name="Pip" agent/></span>
      <span data-part="List row" style={{ width: 440 }}><RequestRow thread={ticket}/></span>
      <span data-part="Project"><ProjectMark id="atlas" name="Atlas" size={20}/></span>
      <span data-part="Toast" style={{ marginLeft: 32 }}><ToastSlot rank={1}/></span>
    </div>
    <div className="samples workbench" style={{ marginTop: 28, marginBottom: 24 }}><strong>Tickets</strong>
      <div className="ticket-lanes">
        {['Rest', 'Hover', 'Selected'].map(state => <section className="ticket-lane" data-lane="todo" key={state}>
          <div className="ticket-stack" data-part={`Ticket/${state}`}>
            <ThreadCard thread={ticket} laneStatus="todo" menuTools canMark selected={state === 'Selected'} row={false}
              registerTicket={null} submitter asking={null} onMenu={() => {}} onSelect={() => {}}/>
          </div>
        </section>)}
      </div>
    </div>
    <div className="samples"><strong>Menu</strong><span data-part="Priority menu"><PriorityMenu value="high" onPick={() => {}}/></span>
      <strong>Sheet</strong><span data-part="Sheet"><Sheet open className="confirm-layer" label="Remove route" onClose={() => {}}>
        <h2>Remove route?</h2><p>River walk</p><div className="confirm-layer-actions"><button className="secondary">Cancel</button><button className="danger">Remove</button></div>
      </Sheet></span>
    </div>
  </div>;
}

createRoot(document.getElementById('gallery')!).render(<Gallery/>);
notify('Route saved');
