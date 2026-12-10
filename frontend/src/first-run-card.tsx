// FirstRunCard shows on the Requests page while only the empty practice
// project exists. It points the operator at the two ways to bring their own code.
export function FirstRunCard() {
  return <section className="panel first-run" aria-labelledby="first-run-title">
    <p className="eyebrow">Start here</p>
    <h2 id="first-run-title">Work on your own website</h2>
    <p className="muted">Factory has only an empty practice project for now. To work on your own code, connect it first.</p>
    <div className="actions">
      <a href="#harness">Paste a link to a public repository</a>
      <a className="secondary" href="#harness">Connect GitHub</a>
      <a className="secondary" href="#harness">Use a folder in your projects folder</a>
    </div>
    <p className="muted">A public link works for code on GitLab or another host, and finished work comes back as a download. Connect GitHub for private repositories and pull requests. A folder in your projects folder keeps each result as a branch you can apply or undo.</p>
  </section>;
}
