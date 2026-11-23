// 利用本轮真 Broker 的三阶段输出，复现旧版无凭据、目标已合法推进的接管。
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import org.apache.rocketmq.common.message.MessageExt;

final class ReviewedCases {
    static void run(CutoverCases c) throws Exception {
        String project = System.getenv("CUTOVER_PROJECT");
        Path dir = Paths.get("/cutover-evidence");
        // 仅操作测试尾态。上例的物流组已清空位点，信号组与失配凭据仍存在。
        c.api.deleteSubscriptionGroup(c.BROKER, c.SIGNALS, true, c.TIMEOUT);
        for (String g : c.api.getAllSubscriptionGroup(c.BROKER, c.TIMEOUT).getSubscriptionGroupTable().keySet())
            if (g.startsWith(c.SEAL)) c.api.deleteSubscriptionGroup(c.BROKER, g, false, c.TIMEOUT);
        c.commit(c.OLD, c.logistics, 3);
        c.commit(c.OLD, "vc_product", 1);
        Files.write(dir.resolve("agent-stop.log"), Arrays.asList(" Container " + project + "-agent-1 Stopping ",
            " Container " + project + "-agent-1 Stopped "), StandardCharsets.UTF_8);
        String[] names = {"migration-plan.log", "migration-apply.log", "migration-after.log"};
        String[] modes = {"--plan", "--migrate-stopped", "--plan"};
        for (int i = 0; i < modes.length; i++) {
            PrintStream original = System.out;
            try (PrintStream log = new PrintStream(dir.resolve(names[i]).toFile(), "UTF-8")) {
                System.setOut(log);
                String container = " Container " + project + "-rocketmq-topics-run-a0" + i;
                log.println(container + " Creating ");
                log.println(container + " Created ");
                c.run(modes[i], c.verified);
            } finally {
                System.setOut(original);
            }
        }
        for (String g : c.api.getAllSubscriptionGroup(c.BROKER, c.TIMEOUT).getSubscriptionGroupTable().keySet())
            if (g.startsWith(c.SEAL)) c.api.deleteSubscriptionGroup(c.BROKER, g, false, c.TIMEOUT);
        c.send(c.logistics, 1);
        MessageExt message = c.pop(c.LOGISTICS);
        c.ack(c.LOGISTICS, message);
        c.deny("bootstrap", "已有目标位点异常");
        String adopt = "cd /cutover-evidence; export CUTOVER_REVIEW_SHA256=$(sha256sum agent-stop.log migration-plan.log "
            + "migration-apply.log migration-after.log | sha256sum | cut -d' ' -f1); exec bash /topics.sh --adopt-reviewed";
        Process badHash = new ProcessBuilder("env", "CUTOVER_REVIEW_SHA256=" + String.join("", Collections.nCopies(64, "0")),
            "bash", "/topics.sh", "--adopt-reviewed").redirectErrorStream(true).start();
        String output;
        try (Scanner scanner = new Scanner(badHash.getInputStream(), "UTF-8").useDelimiter("\\A")) {
            output = scanner.hasNext() ? scanner.next() : "";
        }
        AgentOffsets.require(badHash.waitFor() != 0 && output.contains("审核摘要不符"), "应拒绝错误审核摘要: " + output);
        System.out.println("PASS 显式接管拒绝错误审核摘要");
        c.register(false, "TAG", "updated");
        Process incomplete = new ProcessBuilder("bash", "-ec", adopt).redirectErrorStream(true).start();
        try (Scanner scanner = new Scanner(incomplete.getInputStream(), "UTF-8").useDelimiter("\\A")) {
            output = scanner.hasNext() ? scanner.next() : "";
        }
        AgentOffsets.require(incomplete.waitFor() != 0 && output.contains("在线过滤不符"), "漏订物流 Tag 时不得接管: " + output);
        c.unregister();
        c.deny("bootstrap", "已有目标位点异常");
        System.out.println("PASS 证据完整但漏订物流 Tag 时拒绝接管，未签发凭据");
        AgentOffsets.require(new ProcessBuilder("bash", "-ec", adopt).inheritIO().start().waitFor() == 0, "显式接管失败");
        c.run("bootstrap", c.verified);
        AgentOffsets.require(c.pos(c.LOGISTICS, c.logistics) == 4 && c.pos(c.OLD, c.logistics) == 3
            && c.pos(c.OLD, c.order) == 1, "历史接管改写位点");
        System.out.println("PASS 完整三阶段回执接管，目标 4、原组 3、订单 1 保持，普通入口随后通过");
    }
}
