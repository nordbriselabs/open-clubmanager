import { keyframes } from "@mui/material/styles";

export const fadeUp = keyframes`
    from { opacity: 0; transform: translateY(18px); filter: blur(4px); }
    to { opacity: 1; transform: translateY(0); filter: blur(0); }
`;

export const fadeIn = keyframes`
    from { opacity: 0; }
    to { opacity: 1; }
`;

export const slideInLeft = keyframes`
    from { opacity: 0; transform: translateX(-16px); }
    to { opacity: 1; transform: translateX(0); }
`;

export const kenBurns = keyframes`
    from { transform: scale(1.04) translate3d(0, 0, 0); }
    to { transform: scale(1.16) translate3d(-1.5%, -2%, 0); }
`;

/** Wind lines of the nordbriselabs look: a short dash travels along each path. */
export const blow = keyframes`
    from { stroke-dashoffset: 1580; }
    to { stroke-dashoffset: 0; }
`;

export const shake = keyframes`
    10%, 90% { transform: translateX(-1px); }
    20%, 80% { transform: translateX(3px); }
    30%, 50%, 70% { transform: translateX(-6px); }
    40%, 60% { transform: translateX(6px); }
`;

export const sheen = keyframes`
    from { transform: translateX(-120%) skewX(-20deg); }
    to { transform: translateX(260%) skewX(-20deg); }
`;

export const EASE = "cubic-bezier(0.22, 1, 0.36, 1)";

/** Entrance animation with a staggered delay (in seconds). */
export const reveal = (delay: number, anim = fadeUp, duration = 0.8) =>
    `${anim} ${duration}s ${EASE} ${delay}s both`;
