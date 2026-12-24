// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { PillTabs, type PillTabsProps } from "./PillTabs";

export default function TabSwitch<T extends string>(props: PillTabsProps<T>) {
	return (
		<div className="z-50 flex flex-col items-start rounded-[50px] server-info-tab">
			<PillTabs {...props} />
		</div>
	);
}
