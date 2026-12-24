import { FC, lazy, useState } from "preact/compat";
import { HashRouter, Route, Routes } from "react-router-dom";
import router from "./router";
import AppContextProvider from "./contexts/AppContextProvider";
import MainLayout from "./layouts/MainLayout/MainLayout";
import CustomPanel from "./pages/CustomPanel";
import ThemeProvider from "./components/Main/ThemeProvider/ThemeProvider";

const DashboardsLayout = lazy(() => import("./pages/PredefinedPanels"));
const CardinalityPanel = lazy(() => import("./pages/CardinalityPanel"));
const TopQueries = lazy(() => import("./pages/TopQueries"));
const TracePage = lazy(() => import("./pages/TracePage"));
const ExploreMetrics = lazy(() => import("./pages/ExploreMetrics"));
const PreviewIcons = lazy(() => import("./components/Main/Icons/PreviewIcons"));
const WithTemplate = lazy(() => import("./pages/WithTemplate"));
const Relabel = lazy(() => import("./pages/Relabel"));
const ActiveQueries = lazy(() => import("./pages/ActiveQueries"));
const QueryAnalyzer = lazy(() => import("./pages/QueryAnalyzer"));
const DownsamplingFilters = lazy(() => import("./pages/DownsamplingFilters"));
const RetentionFilters = lazy(() => import("./pages/RetentionFilters"));
const RawQueryPage = lazy(() => import("./pages/RawQueryPage"));
const ExploreRules = lazy(() => import("./pages/ExploreAlerts/ExploreRules"));
const ExploreNotifiers = lazy(() => import("./pages/ExploreAlerts/ExploreNotifiers"));

const App: FC = () => {
  const [loadedTheme, setLoadedTheme] = useState(false);

  return (
    <>
      <HashRouter>
        <AppContextProvider>
          <>
            <ThemeProvider onLoaded={setLoadedTheme} />
            {loadedTheme && (
              <Routes>
                <Route
                  path={"/"}
                  element={<MainLayout />}
                >
                  <Route
                    path={router.home}
                    element={<CustomPanel />}
                  />
                  <Route
                    path={router.rawQuery}
                    element={<RawQueryPage />}
                  />
                  <Route
                    path={router.metrics}
                    element={<ExploreMetrics />}
                  />
                  <Route
                    path={router.cardinality}
                    element={<CardinalityPanel />}
                  />
                  <Route
                    path={router.topQueries}
                    element={<TopQueries />}
                  />
                  <Route
                    path={router.trace}
                    element={<TracePage />}
                  />
                  <Route
                    path={router.queryAnalyzer}
                    element={<QueryAnalyzer />}
                  />
                  <Route
                    path={router.dashboards}
                    element={<DashboardsLayout />}
                  />
                  <Route
                    path={router.withTemplate}
                    element={<WithTemplate />}
                  />
                  <Route
                    path={router.relabel}
                    element={<Relabel />}
                  />
                  <Route
                    path={router.activeQueries}
                    element={<ActiveQueries />}
                  />
                  <Route
                    path={router.icons}
                    element={<PreviewIcons />}
                  />
                  <Route
                    path={router.downsamplingDebug}
                    element={<DownsamplingFilters />}
                  />
                  <Route
                    path={router.retentionDebug}
                    element={<RetentionFilters />}
                  />
                  <Route
                    path={router.rules}
                    element={<ExploreRules />}
                  />
                  <Route
                    path={router.notifiers}
                    element={<ExploreNotifiers />}
                  />
                </Route>
              </Routes>
            )}
          </>
        </AppContextProvider>
      </HashRouter>
    </>
  );
};

export default App;
