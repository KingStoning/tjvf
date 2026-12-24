// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { ALL_GROUPS } from "@/features/servers/selectors";
import { PillTabs } from "./PillTabs";

export default function GroupSwitch({
	tabs,
	currentTab,
	setCurrentTab,
}: {
	tabs: string[];
	currentTab: string;
	setCurrentTab: (tab: string) => void;
}) {
	const { t } = useTranslation();
	const scrollRef = useRef<HTMLDivElement>(null);
	const activeRef = useRef<HTMLButtonElement>(null);

	useEffect(() => {
		const container = scrollRef.current;
		if (!container) return;
		const onWheel = (e: WheelEvent) => {
			if (container.scrollWidth <= container.clientWidth) return;
			e.preventDefault();
			container.scrollLeft += e.deltaY;
		};
		container.addEventListener("wheel", onWheel, { passive: false });
		return () => container.removeEventListener("wheel", onWheel);
	}, []);

	// 分组较多时，把当前分组滚动到可见区域中间。
	// biome-ignore lint/correctness/useExhaustiveDependencies: 切换分组后重新定位。
	useEffect(() => {
		const active = activeRef.current;
		const container = scrollRef.current;
		if (!active || !container) return;
		container.scrollLeft = Math.max(
			0,
			active.offsetLeft - container.clientWidth / 2 + active.offsetWidth / 2,
		);
	}, [currentTab, tabs]);

	if (tabs.length === 1) return null;

	return (
		<div
			ref={scrollRef}
			className="scrollbar-hidden z-50 flex flex-col items-start overflow-x-scroll rounded-[50px]"
		>
			<PillTabs
				label={t("group.label")}
				tabs={tabs}
				currentTab={currentTab}
				setCurrentTab={setCurrentTab}
				renderTab={(tab) => (tab === ALL_GROUPS ? t("group.all") : tab)}
				activeRef={activeRef}
			/>
		</div>
	);
}
