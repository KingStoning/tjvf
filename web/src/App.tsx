// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import {
	BrowserRouter,
	Navigate,
	Route,
	Routes,
	useLocation,
	useParams,
} from "react-router-dom";
import { DashCommand } from "./components/DashCommand";
import ErrorBoundary from "./components/ErrorBoundary";
import Footer from "./components/Footer";
import Header from "./components/Header";
import LocalErrorBoundary from "./components/LocalErrorBoundary";
import HomeSkeleton from "./components/loading/HomeSkeleton";
import { ServerDetailPageLoading } from "./components/loading/ServerDetailLoading";
import RetryableLazy from "./components/RetryableLazy";
import { BackendErrorState } from "./features/servers/server-states";
import { useSession } from "./hooks/use-session";
import { lazyPage } from "./lib/lazy-page";
import Login from "./pages/Login";
import NotFound from "./pages/NotFound";
import Server from "./pages/Server";
import type { Role } from "./types/api";

const detailPage = lazyPage(() => import("./pages/ServerDetail"));
const alertsPage = lazyPage(() => import("./pages/Alerts"));
const adminPage = lazyPage(() => import("./pages/Admin"));

/** 未登录时转到登录页并记下来处。权限由服务端判定，这里只决定显示什么。 */
function Protected({
	children,
	fallback,
	allow,
}: {
	children: ReactNode;
	fallback: ReactNode;
	allow?: Role;
}) {
	const { data: session, error, refetch } = useSession();
	const location = useLocation();
	if (session === undefined) {
		return error ? (
			<BackendErrorState error={error} onRetry={refetch} />
		) : (
			fallback
		);
	}
	if (session === null) {
		return <Navigate to="/login" replace state={{ from: location.pathname }} />;
	}
	// 不提示“没有权限”，避免向访客暴露管理页的存在。
	return allow && session.user.role !== allow ? <NotFound /> : children;
}

function Detail() {
	const { t } = useTranslation();
	const { id = "" } = useParams();
	return (
		<RetryableLazy
			key={id}
			page={detailPage}
			componentProps={{ nodeId: id }}
			fallback={<ServerDetailPageLoading />}
			title={t("error.detailPageFailed")}
		/>
	);
}

function Shell() {
	const { pathname } = useLocation();
	const { data: session } = useSession();
	const signedIn = Boolean(session);

	useEffect(() => {
		// 预加载失败不影响导航，进入页面时会重试。
		if (signedIn) void detailPage.load().catch(() => undefined);
	}, [signedIn]);

	return (
		<ErrorBoundary>
			<div className="app-shell flex w-full flex-col bg-background">
				<main className="flex z-20 min-h-0 flex-1 flex-col gap-4 p-4 md:p-10 md:pt-8">
					<Header />
					{signedIn && <DashCommand />}
					<LocalErrorBoundary resetKey={pathname} allowReload>
						<Routes>
							<Route path="/login" element={<Login />} />
							<Route
								path="/"
								element={
									<Protected fallback={<HomeSkeleton />}>
										<Server />
									</Protected>
								}
							/>
							<Route
								path="/server/:id"
								element={
									<Protected fallback={<ServerDetailPageLoading />}>
										<Detail />
									</Protected>
								}
							/>
							<Route
								path="/alerts"
								element={
									<Protected fallback={null}>
										<RetryableLazy
											page={alertsPage}
											componentProps={{}}
											fallback={null}
										/>
									</Protected>
								}
							/>
							<Route
								path="/admin"
								element={
									<Protected fallback={null} allow="admin">
										<RetryableLazy
											page={adminPage}
											componentProps={{}}
											fallback={null}
										/>
									</Protected>
								}
							/>
							<Route path="*" element={<NotFound />} />
						</Routes>
					</LocalErrorBoundary>
					<Footer />
				</main>
			</div>
		</ErrorBoundary>
	);
}

export default function App() {
	return (
		<BrowserRouter basename={import.meta.env.BASE_URL}>
			<Shell />
		</BrowserRouter>
	);
}
