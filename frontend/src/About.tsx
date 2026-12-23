import { Browser } from "@wailsio/runtime";
import { useEffect, useState } from "react";
import icon from "@/assets/appicon.png";
import { useDatabases } from "@/context";
import { Backend } from "@/lib/api";

const home = "https://github.com/teeaa/bullsql";

/** The whole page of the About window. */
export function About() {
  const { load } = useDatabases(); // for the theme
  const [version, setVersion] = useState("");
  useEffect(() => {
    void load();
    void Backend.Version().then(setVersion);
  }, [load]);
  return (
    <main className="flex h-full flex-col items-center justify-center gap-1 text-center select-text">
      <img src={icon} alt="" className="size-40" draggable={false} />
      <h1 className="text-lg font-semibold">BullSQL</h1>
      <p>A desktop client for your databases</p>
      <p className="text-muted-foreground">Version {version}</p>
      <a
        href={home}
        className="mt-4 rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
        onClick={(e) => {
          e.preventDefault(); // or the site would replace this page
          void Browser.OpenURL(home);
        }}
      >
        {home}
      </a>
    </main>
  );
}
