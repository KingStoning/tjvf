// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { QueryClientProvider } from "@tanstack/react-query";
import ReactDOM from "react-dom/client";
import { Toaster } from "sonner";
import App from "./App";
import { ThemeProvider } from "./components/ThemeProvider";
import { CommandProvider } from "./context/command-provider";
import { createQueryClient } from "./lib/query-client";
import "./i18n";
import "./index.css";

const rootElement = document.getElementById("root");
if (!rootElement) {
	throw new Error("Root element not found");
}

ReactDOM.createRoot(rootElement).render(
	<ThemeProvider storageKey="vite-ui-theme">
		<QueryClientProvider client={createQueryClient()}>
			<CommandProvider>
				<App />
				<Toaster
					duration={4000}
					toastOptions={{
						classNames: {
							default:
								"w-fit rounded-full px-2.5 py-1.5 bg-neutral-100 border border-neutral-200 backdrop-blur-xl shadow-none",
						},
					}}
					position="top-center"
					className={"flex items-center justify-center"}
				/>
			</CommandProvider>
		</QueryClientProvider>
	</ThemeProvider>,
);
