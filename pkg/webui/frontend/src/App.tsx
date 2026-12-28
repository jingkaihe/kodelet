import { lazy, Suspense, useEffect, useRef } from 'react';
import { Outlet, Route, BrowserRouter as Router, Routes } from 'react-router';
import { WebPlugins } from './plugins/WebPlugins';

const ChatPage = lazy(() => import('./pages/ChatPage'));
const ProjectPanelPage = lazy(() => import('./pages/ProjectPanelPage'));
const TerminalPage = lazy(() => import('./pages/TerminalPage'));
const UserLoginPage = lazy(() => import('./pages/UserLoginPage'));
const RunnerEnrollmentPage = lazy(() => import('./pages/RunnerEnrollmentPage'));
const SignedOutPage = lazy(() => import('./pages/SignedOutPage'));

function App() {
  const appRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const app = appRef.current;
    if (!app) {
      return undefined;
    }

    const viewport = window.visualViewport;
    const updateViewportBounds = () => {
      const followsVisualViewport = Math.abs((viewport?.scale ?? 1) - 1) < 0.01;
      app.style.setProperty(
        '--app-viewport-top',
        `${followsVisualViewport ? (viewport?.offsetTop ?? 0) : 0}px`
      );
      app.style.setProperty(
        '--app-viewport-left',
        `${followsVisualViewport ? (viewport?.offsetLeft ?? 0) : 0}px`
      );
      app.style.setProperty(
        '--app-viewport-width',
        `${followsVisualViewport ? (viewport?.width ?? window.innerWidth) : window.innerWidth}px`
      );
      app.style.setProperty(
        '--app-viewport-height',
        `${followsVisualViewport ? (viewport?.height ?? window.innerHeight) : window.innerHeight}px`
      );
    };

    updateViewportBounds();
    window.addEventListener('resize', updateViewportBounds);
    viewport?.addEventListener('resize', updateViewportBounds);
    viewport?.addEventListener('scroll', updateViewportBounds);

    return () => {
      window.removeEventListener('resize', updateViewportBounds);
      viewport?.removeEventListener('resize', updateViewportBounds);
      viewport?.removeEventListener('scroll', updateViewportBounds);
    };
  }, []);

  return (
    <Router>
      <div className="app-viewport h-full min-h-0 overflow-hidden" ref={appRef}>
        <Suspense fallback={<output className="app-loading">Loading Kodelet…</output>}>
          <Routes>
            <Route
              element={
                <WebPlugins>
                  <Outlet />
                </WebPlugins>
              }
            >
              <Route path="/" element={<ChatPage />} />
              <Route path="/c/:id" element={<ChatPage />} />
            </Route>
            <Route path="/projects/:id/panels/:name" element={<ProjectPanelPage />} />
            <Route path="/terminal" element={<TerminalPage />} />
            <Route path="/auth/device" element={<UserLoginPage />} />
            <Route path="/auth/signed-out" element={<SignedOutPage />} />
            <Route path="/runner/enroll" element={<RunnerEnrollmentPage />} />
          </Routes>
        </Suspense>
      </div>
    </Router>
  );
}

export default App;
