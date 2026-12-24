// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	ServerDetailChartLoading,
	ServerDetailLoading,
} from "@/components/loading/ServerDetailLoading";
import ServerDetailChart from "@/components/ServerDetailChart";
import ServerDetailOverview from "@/components/ServerDetailOverview";
import TabSwitch from "@/components/TabSwitch";
import { Separator } from "@/components/ui/separator";
import { AlertList } from "@/features/alerts/AlertList";
import { BackendErrorState } from "@/features/servers/server-states";
import { useNode } from "@/hooks/use-monitoring";
import { isNotFoundError } from "@/lib/http";
import NotFound from "./NotFound";

const TABS = ["detail", "alerts"] as const;

export default function ServerDetail({ nodeId }: { nodeId: string }) {
	const { t } = useTranslation();
	const { data: node, error, refetch } = useNode(nodeId);
	const [tab, setTab] = useState<(typeof TABS)[number]>("detail");

	useEffect(() => {
		window.scrollTo({ top: 0, left: 0, behavior: "instant" });
	}, []);

	// 设备被撤销或移出授权分组后，不继续显示之前的内容。
	if (isNotFoundError(error)) {
		return <NotFound message={t("detail.notFound")} />;
	}
	if (!node && error) {
		return <BackendErrorState error={error} onRetry={refetch} />;
	}

	return (
		<div className="mx-auto w-full max-w-5xl px-0 flex flex-col gap-4 server-info">
			{node ? <ServerDetailOverview node={node} /> : <ServerDetailLoading />}
			<section className="flex items-center my-2 w-full">
				<Separator className="flex-1" />
				<div className="flex justify-center w-full max-w-50">
					<TabSwitch
						label={t("detail.tabs.label")}
						tabs={TABS}
						currentTab={tab}
						setCurrentTab={setTab}
						renderTab={(value) => t(`detail.tabs.${value}`)}
					/>
				</div>
				<Separator className="flex-1" />
			</section>
			{tab === "detail" ? (
				node ? (
					<ServerDetailChart node={node} />
				) : (
					<ServerDetailChartLoading />
				)
			) : (
				<AlertList nodeId={nodeId} />
			)}
		</div>
	);
}
