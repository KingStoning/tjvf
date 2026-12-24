import type { ComponentProps } from "react";
import { Link } from "react-router-dom";
import { FROM_APP, nodePath, rememberScroll } from "@/lib/navigation";

/** 指向设备详情的真实链接，可用键盘操作或在新标签页打开。 */
export function NodeLink({
	nodeId,
	...props
}: { nodeId: string } & Omit<
	ComponentProps<typeof Link>,
	"to" | "state" | "onClick"
>) {
	return (
		<Link
			{...props}
			to={nodePath(nodeId)}
			state={FROM_APP}
			onClick={rememberScroll}
		/>
	);
}
