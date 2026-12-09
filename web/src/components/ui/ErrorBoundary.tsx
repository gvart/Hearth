// A page that fails to draw (its code did not arrive, or it broke) says so inside the content area,
// with a way to try again, instead of blanking the whole app. Its words are in src/pageerror.ts.

import { Component, type ReactNode } from 'react';
import { pageErrorText, retryFailedLoads } from '../../pageerror.ts';
import { Button } from './Button.tsx';
import { Alert } from './feedback.tsx';
import './errorboundary.css';

interface Props {
  /** A change of this (another page, the hub back) clears the error and draws the page again. */
  resetKey: string;
  /** Whether the hub is not answering now: said in the message. */
  hubDown?: boolean;
  /** Told of every error caught, so the app can check whether the hub still answers. */
  onError?: (error: unknown) => void;
  children: ReactNode;
}

interface State {
  error: unknown;
  failed: boolean;
  key: string;
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: undefined, failed: false, key: this.props.resetKey };

  static getDerivedStateFromError(error: unknown): Partial<State> {
    return { error, failed: true };
  }

  static getDerivedStateFromProps(props: Props, state: State): Partial<State> | null {
    if (props.resetKey === state.key) {
      return null;
    }
    // The page is drawn again: a page whose code did not arrive loads it again.
    retryFailedLoads();
    return { error: undefined, failed: false, key: props.resetKey };
  }

  componentDidCatch(error: unknown) {
    this.props.onError?.(error);
  }

  retry = () => {
    retryFailedLoads();
    this.setState({ error: undefined, failed: false });
  };

  render() {
    if (!this.state.failed) {
      return this.props.children;
    }
    const text = pageErrorText(this.state.error, this.props.hubDown ?? false);
    return (
      <main className="content">
        <Alert
          type="error"
          header={text.header}
          action={
            <span className="page-error-actions">
              {/* A reload while the hub is down would land on the browser's own error page. */}
              {this.props.hubDown ? null : (
                <Button
                  variant="ghost"
                  onClick={() => {
                    window.location.reload();
                  }}
                >
                  Reload Hearth
                </Button>
              )}
              <Button onClick={this.retry}>Retry</Button>
            </span>
          }
        >
          {text.detail}
        </Alert>
      </main>
    );
  }
}
