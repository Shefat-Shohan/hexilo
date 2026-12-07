import { useEffect, useState } from "react";
import RunsPage from "./RunsPage";
import RunView from "./RunView";

// Hash routes: "#/" (runs) and "#/runs/<id>" (live run). Hash routing needs
// no server config and survives a reload behind nginx or the Vite proxy.
function parse(hash: string): { page: "runs" } | { page: "run"; id: number } {
  const m = /^#\/runs\/(\d+)$/.exec(hash);
  return m ? { page: "run", id: Number(m[1]) } : { page: "runs" };
}

export default function App() {
  const [route, setRoute] = useState(() => parse(window.location.hash));
  useEffect(() => {
    const on = () => setRoute(parse(window.location.hash));
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  const navigate = (hash: string) => {
    window.location.hash = hash;
  };

  return (
    <main className="mx-auto flex min-h-screen max-w-[1400px] flex-col px-4 py-8 sm:px-6">
      {route.page === "run" ? <RunView key={route.id} runId={route.id} /> : <RunsPage navigate={navigate} />}
    </main>
  );
}
