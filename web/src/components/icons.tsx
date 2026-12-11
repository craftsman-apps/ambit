// Icons copied from Lucide 0.460.0 (https://lucide.dev), ISC License. See NOTICE. No npm package: only the icons the
// console uses, as data. Style: 16 px, stroke 1.75, round ends, currentColor (grey by default; the parent sets the color).
// Copyright (c) for portions of Lucide are held by Cole Bemis 2013-2022 as part of Feather (MIT).
// All other copyright (c) for Lucide are held by Lucide Contributors 2022.
import type { SVGProps } from "react";

type Node = readonly [tag: "path" | "rect" | "circle" | "line" | "polyline", attrs: Record<string, string>];

function icon(nodes: readonly Node[]) {
  return function Icon({ className = "size-4", strokeWidth = 1.75, ...rest }: SVGProps<SVGSVGElement>) {
    return (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={strokeWidth} strokeLinecap="round" strokeLinejoin="round"
        className={className} aria-hidden="true" focusable="false" {...rest}>
        {nodes.map(([Tag, attrs], i) => <Tag key={i} {...attrs} />)}
      </svg>
    );
  };
}

export const LayoutDashboardIcon = icon([["rect", {"width":"7","height":"9","x":"3","y":"3","rx":"1"}], ["rect", {"width":"7","height":"5","x":"14","y":"3","rx":"1"}], ["rect", {"width":"7","height":"9","x":"14","y":"12","rx":"1"}], ["rect", {"width":"7","height":"5","x":"3","y":"16","rx":"1"}]]);
export const SparklesIcon = icon([["path", {"d":"M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z"}], ["path", {"d":"M20 3v4"}], ["path", {"d":"M22 5h-4"}], ["path", {"d":"M4 17v2"}], ["path", {"d":"M5 18H3"}]]);
export const ShieldCheckIcon = icon([["path", {"d":"M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"}], ["path", {"d":"m9 12 2 2 4-4"}]]);
export const ServerIcon = icon([["rect", {"width":"20","height":"8","x":"2","y":"2","rx":"2","ry":"2"}], ["rect", {"width":"20","height":"8","x":"2","y":"14","rx":"2","ry":"2"}], ["line", {"x1":"6","x2":"6.01","y1":"6","y2":"6"}], ["line", {"x1":"6","x2":"6.01","y1":"18","y2":"18"}]]);
export const WalletIcon = icon([["path", {"d":"M19 7V4a1 1 0 0 0-1-1H5a2 2 0 0 0 0 4h15a1 1 0 0 1 1 1v4h-3a2 2 0 0 0 0 4h3a1 1 0 0 0 1-1v-2a1 1 0 0 0-1-1"}], ["path", {"d":"M3 5v14a2 2 0 0 0 2 2h15a1 1 0 0 0 1-1v-4"}]]);
export const ScrollTextIcon = icon([["path", {"d":"M15 12h-5"}], ["path", {"d":"M15 8h-5"}], ["path", {"d":"M19 17V5a2 2 0 0 0-2-2H4"}], ["path", {"d":"M8 21h12a2 2 0 0 0 2-2v-1a1 1 0 0 0-1-1H11a1 1 0 0 0-1 1v1a2 2 0 1 1-4 0V5a2 2 0 1 0-4 0v2a1 1 0 0 0 1 1h3"}]]);
export const ChartColumnIcon = icon([["path", {"d":"M3 3v16a2 2 0 0 0 2 2h16"}], ["path", {"d":"M18 17V9"}], ["path", {"d":"M13 17V5"}], ["path", {"d":"M8 17v-3"}]]);
export const PiggyBankIcon = icon([["path", {"d":"M19 5c-1.5 0-2.8 1.4-3 2-3.5-1.5-11-.3-11 5 0 1.8 0 3 2 4.5V20h4v-2h3v2h4v-4c1-.5 1.7-1 2-2h2v-4h-2c0-1-.5-1.5-1-2V5z"}], ["path", {"d":"M2 9v1c0 1.1.9 2 2 2h1"}], ["path", {"d":"M16 11h.01"}]]);
export const PlugIcon = icon([["path", {"d":"M12 22v-5"}], ["path", {"d":"M9 8V2"}], ["path", {"d":"M15 8V2"}], ["path", {"d":"M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z"}]]);
export const KeyRoundIcon = icon([["path", {"d":"M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z"}], ["circle", {"cx":"16.5","cy":"7.5","r":".5","fill":"currentColor"}]]);
export const BotIcon = icon([["path", {"d":"M12 8V4H8"}], ["rect", {"width":"16","height":"12","x":"4","y":"8","rx":"2"}], ["path", {"d":"M2 14h2"}], ["path", {"d":"M20 14h2"}], ["path", {"d":"M15 13v2"}], ["path", {"d":"M9 13v2"}]]);
export const FingerprintIcon = icon([["path", {"d":"M12 10a2 2 0 0 0-2 2c0 1.02-.1 2.51-.26 4"}], ["path", {"d":"M14 13.12c0 2.38 0 6.38-1 8.88"}], ["path", {"d":"M17.29 21.02c.12-.6.43-2.3.5-3.02"}], ["path", {"d":"M2 12a10 10 0 0 1 18-6"}], ["path", {"d":"M2 16h.01"}], ["path", {"d":"M21.8 16c.2-2 .131-5.354 0-6"}], ["path", {"d":"M5 19.5C5.5 18 6 15 6 12a6 6 0 0 1 .34-2"}], ["path", {"d":"M8.65 22c.21-.66.45-1.32.57-2"}], ["path", {"d":"M9 6.8a6 6 0 0 1 9 5.2v2"}]]);
export const BlocksIcon = icon([["rect", {"width":"7","height":"7","x":"14","y":"3","rx":"1"}], ["path", {"d":"M10 21V8a1 1 0 0 0-1-1H4a1 1 0 0 0-1 1v12a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-5a1 1 0 0 0-1-1H3"}]]);
export const KeySquareIcon = icon([["path", {"d":"M12.4 2.7a2.5 2.5 0 0 1 3.4 0l5.5 5.5a2.5 2.5 0 0 1 0 3.4l-3.7 3.7a2.5 2.5 0 0 1-3.4 0L8.7 9.8a2.5 2.5 0 0 1 0-3.4z"}], ["path", {"d":"m14 7 3 3"}], ["path", {"d":"m9.4 10.6-6.814 6.814A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814"}]]);
export const UserCogIcon = icon([["circle", {"cx":"18","cy":"15","r":"3"}], ["circle", {"cx":"9","cy":"7","r":"4"}], ["path", {"d":"M10 15H6a4 4 0 0 0-4 4v2"}], ["path", {"d":"m21.7 16.4-.9-.3"}], ["path", {"d":"m15.2 13.9-.9-.3"}], ["path", {"d":"m16.6 18.7.3-.9"}], ["path", {"d":"m19.1 12.2.3-.9"}], ["path", {"d":"m19.6 18.7-.4-1"}], ["path", {"d":"m16.8 12.3-.4-1"}], ["path", {"d":"m14.3 16.6 1-.4"}], ["path", {"d":"m20.7 13.8 1-.4"}]]);
export const UserMinusIcon = icon([["path", {"d":"M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"}], ["circle", {"cx":"9","cy":"7","r":"4"}], ["line", {"x1":"22","x2":"16","y1":"11","y2":"11"}]]);
export const ArchiveIcon = icon([["rect", {"width":"20","height":"5","x":"2","y":"3","rx":"1"}], ["path", {"d":"M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"}], ["path", {"d":"M10 12h4"}]]);
export const ActivityIcon = icon([["path", {"d":"M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"}]]);
export const PanelLeftCloseIcon = icon([["rect", {"width":"18","height":"18","x":"3","y":"3","rx":"2"}], ["path", {"d":"M9 3v18"}], ["path", {"d":"m16 15-3-3 3-3"}]]);
export const PanelLeftOpenIcon = icon([["rect", {"width":"18","height":"18","x":"3","y":"3","rx":"2"}], ["path", {"d":"M9 3v18"}], ["path", {"d":"m14 9 3 3-3 3"}]]);
export const MenuIcon = icon([["line", {"x1":"4","x2":"20","y1":"12","y2":"12"}], ["line", {"x1":"4","x2":"20","y1":"6","y2":"6"}], ["line", {"x1":"4","x2":"20","y1":"18","y2":"18"}]]);
export const XIcon = icon([["path", {"d":"M18 6 6 18"}], ["path", {"d":"m6 6 12 12"}]]);
export const SettingsIcon = icon([["path", {"d":"M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"}], ["circle", {"cx":"12","cy":"12","r":"3"}]]);
export const ArrowLeftIcon = icon([["path", {"d":"m12 19-7-7 7-7"}], ["path", {"d":"M19 12H5"}]]);
export const LogOutIcon = icon([["path", {"d":"M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"}], ["polyline", {"points":"16 17 21 12 16 7"}], ["line", {"x1":"21","x2":"9","y1":"12","y2":"12"}]]);
export const BookOpenIcon = icon([["path", {"d":"M12 7v14"}], ["path", {"d":"M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"}]]);
export const ExternalLinkIcon = icon([["path", {"d":"M15 3h6v6"}], ["path", {"d":"M10 14 21 3"}], ["path", {"d":"M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"}]]);
export const CircleAlertIcon = icon([["circle", {"cx":"12","cy":"12","r":"10"}], ["line", {"x1":"12","x2":"12","y1":"8","y2":"12"}], ["line", {"x1":"12","x2":"12.01","y1":"16","y2":"16"}]]);
export const CircleHelpIcon = icon([["circle", {"cx":"12","cy":"12","r":"10"}], ["path", {"d":"M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3"}], ["path", {"d":"M12 17h.01"}]]);
export const LandmarkIcon = icon([["line", {"x1":"3","x2":"21","y1":"22","y2":"22"}], ["line", {"x1":"6","x2":"6","y1":"18","y2":"11"}], ["line", {"x1":"10","x2":"10","y1":"18","y2":"11"}], ["line", {"x1":"14","x2":"14","y1":"18","y2":"11"}], ["line", {"x1":"18","x2":"18","y1":"18","y2":"11"}]]);
export const FileSearchIcon = icon([["path", {"d":"M14 2v4a2 2 0 0 0 2 2h4"}], ["path", {"d":"M4.268 21a2 2 0 0 0 1.727 1H18a2 2 0 0 0 2-2V7l-5-5H6a2 2 0 0 0-2 2v3"}], ["path", {"d":"m9 18-1.5-1.5"}], ["circle", {"cx":"5","cy":"14","r":"3"}]]);
export const CircleUserRoundIcon = icon([["path", {"d":"M18 20a6 6 0 0 0-12 0"}], ["circle", {"cx":"12","cy":"10","r":"4"}], ["circle", {"cx":"12","cy":"12","r":"10"}]]);
export const GithubIcon = icon([["path", {"d":"M15 22v-4a4.8 4.8 0 0 0-1-3.5c3 0 6-2 6-5.5.08-1.25-.27-2.48-1-3.5.28-1.15.28-2.35 0-3.5 0 0-1 0-3 1.5-2.64-.5-5.36-.5-8 0C6 2 5 2 5 2c-.3 1.15-.3 2.35 0 3.5A5.403 5.403 0 0 0 4 9c0 3.5 3 5.5 6 5.5-.39.49-.68 1.05-.85 1.65-.17.6-.22 1.23-.15 1.85v4"}], ["path", {"d":"M9 18c-4.51 2-5-2-7-2"}]]);
export const GlobeIcon = icon([["circle", {"cx":"12","cy":"12","r":"10"}], ["path", {"d":"M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"}], ["path", {"d":"M2 12h20"}]]);
export const BugIcon = icon([["path", {"d":"m8 2 1.88 1.88"}], ["path", {"d":"M14.12 3.88 16 2"}], ["path", {"d":"M9 7.13v-1a3.003 3.003 0 1 1 6 0v1"}], ["path", {"d":"M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6"}], ["path", {"d":"M12 20v-9"}], ["path", {"d":"M6.53 9C4.6 8.8 3 7.1 3 5"}], ["path", {"d":"M6 13H2"}], ["path", {"d":"M3 21c0-2.1 1.7-3.9 3.8-4"}], ["path", {"d":"M20.97 5c0 2.1-1.6 3.8-3.5 4"}], ["path", {"d":"M22 13h-4"}], ["path", {"d":"M17.2 17c2.1.1 3.8 1.9 3.8 4"}]]);
export const TagIcon = icon([["path", {"d":"M12.586 2.586A2 2 0 0 0 11.172 2H4a2 2 0 0 0-2 2v7.172a2 2 0 0 0 .586 1.414l8.704 8.704a2.426 2.426 0 0 0 3.42 0l6.58-6.58a2.426 2.426 0 0 0 0-3.42z"}], ["circle", {"cx":"7.5","cy":"7.5","r":".5","fill":"currentColor"}]]);
export const RouteIcon = icon([["circle", {"cx":"6","cy":"19","r":"3"}], ["path", {"d":"M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15"}], ["circle", {"cx":"18","cy":"5","r":"3"}]]);
export const LockIcon = icon([["rect", {"width":"18","height":"11","x":"3","y":"11","rx":"2","ry":"2"}], ["path", {"d":"M7 11V7a5 5 0 0 1 10 0v4"}]]);
