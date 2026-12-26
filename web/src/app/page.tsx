import { Audience } from "@/components/Audience";
import { Drills } from "@/components/Drills";
import { HowItWorks } from "@/components/HowItWorks";
import { Lab } from "@/components/Lab";
import { Operations } from "@/components/Operations";
import { Race } from "@/components/Race";
import { Recovery } from "@/components/Recovery";
import { WaitingRoom } from "@/components/WaitingRoom";

export default function Page() {
  return (
    <Race>
      <Lab />
      <Drills />
      <WaitingRoom />
      <Audience />
      <Recovery />
      <Operations />
      <HowItWorks />
    </Race>
  );
}
