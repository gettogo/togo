import { Component, type ErrorInfo, type ReactNode } from "react";

// A fault while drawing would otherwise leave the window empty with
// nothing to go on. The window says that it failed and what the fault was,
// and offers to load again; the helper and its jobs are not affected.

export class Failed extends Component<{ children: ReactNode }, { fault: string | null }> {
  override state = { fault: null as string | null };

  static getDerivedStateFromError(e: unknown) {
    return { fault: e instanceof Error ? `${e.name}: ${e.message}` : String(e) };
  }

  override componentDidCatch(e: unknown, info: ErrorInfo) {
    console.error(e, info.componentStack);
  }

  override render() {
    if (this.state.fault === null) return this.props.children;
    return (
      <main className="failed" role="alert">
        <h1>This window could not draw itself</h1>
        <p>Your jobs keep running. Loading the window again usually brings it back.</p>
        <pre>{this.state.fault}</pre>
        <button tabIndex={0} className="btn" onClick={() => location.reload()}>Load again</button>
      </main>
    );
  }
}
