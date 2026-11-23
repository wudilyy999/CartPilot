// 只接受运维已审核的完整原始输出。先对同一批字节校验摘要，再逐队列核对其语义。
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.MessageDigest;
import java.util.*;
import java.util.regex.*;
import org.apache.rocketmq.common.message.MessageQueue;

final class LegacyReceipt {
    private static String hex(byte[] bytes) {
        StringBuilder text = new StringBuilder();
        for (byte b : bytes) text.append(String.format("%02x", b));
        return text.toString();
    }

    static Map<MessageQueue, Long> read(Path directory, String project, String reviewedHash) throws Exception {
        AgentOffsets.require(project != null && !project.isEmpty() && reviewedHash != null
            && reviewedHash.matches("[0-9a-f]{64}"), "显式接管需要项目名和已独立审核的 CUTOVER_REVIEW_SHA256");
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        StringBuilder manifest = new StringBuilder();
        Map<String, List<String>> logs = new HashMap<>();
        for (String file : Arrays.asList("agent-stop.log", "migration-plan.log", "migration-apply.log", "migration-after.log")) {
            byte[] bytes = Files.readAllBytes(directory.resolve(file));
            manifest.append(hex(sha.digest(bytes))).append("  ").append(file).append("\n");
            logs.put(file, Arrays.asList(new String(bytes, StandardCharsets.UTF_8).split("\\r?\\n")));
        }
        AgentOffsets.require(hex(sha.digest(manifest.toString().getBytes(StandardCharsets.UTF_8))).equals(reviewedHash),
            "原件清单与运维审核摘要不符");
        List<String> stop = logs.get("agent-stop.log");
        String agent = "Container " + project + "-agent-";
        AgentOffsets.require(!stop.isEmpty(), "缺少 Agent 停机记录");
        Set<String> stopping = new HashSet<>(), stopped = new HashSet<>();
        for (String line : stop) {
            Matcher row = Pattern.compile(Pattern.quote(agent) + "(\\d+) (Stopping|Stopped)").matcher(line.trim());
            AgentOffsets.require(row.matches(), "停机记录的项目或格式不符");
            (row.group(2).equals("Stopped") ? stopped : stopping).add(row.group(1));
        }
        AgentOffsets.require(!stopping.isEmpty() && stopping.equals(stopped), "Agent 停机记录不完整");
        for (String name : Arrays.asList("migration-plan.log", "migration-apply.log", "migration-after.log")) {
            List<String> lines = logs.get(name);
            String prefix = "Container " + project + "-rocketmq-topics-run-";
            AgentOffsets.require(lines.size() >= 2 && lines.get(0).trim().matches(Pattern.quote(prefix) + "[0-9a-f]+ Creating")
                && lines.get(1).trim().equals(lines.get(0).trim().replaceFirst(" Creating$", " Created")),
                "原件的项目或初始化容器不符: " + name);
            logs.put(name, lines.subList(2, lines.size()));
        }
        List<String> plan = logs.get("migration-plan.log"), apply = logs.get("migration-apply.log"),
            after = logs.get("migration-after.log");
        AgentOffsets.require(plan.size() == 57 && apply.size() == 106 && after.size() == 57
            && plan.equals(apply.subList(0, 57)) && plan.get(56).equals("待初始化 48 个队列，保留 0 个已有目标位点")
            && after.get(56).equals("待初始化 0 个队列，保留 48 个已有目标位点")
            && apply.get(105).equals("已逐队列核验六个主题的目标位点"), "缺少完整的计划、写入及立即读回");
        Map<MessageQueue, Long> sources = new LinkedHashMap<>();
        for (String topic : AgentOffsets.TOPICS) {
            boolean order = topic.equals("vc_order");
            String group = AgentOffsets.target(topic);
            for (int id = 0; id < 8; id++) {
                int index = sources.size();
                MessageQueue q = new MessageQueue(topic, AgentOffsets.NAME, id);
                String destination = order ? "" : " " + group + "=null";
                Matcher row = Pattern.compile(Pattern.quote(q + " old=") + "(null|\\d+)" + Pattern.quote(destination)
                    + " range=\\[(\\d+),(\\d+)\\]" + (order ? " 保留" : "")).matcher(plan.get(index));
                AgentOffsets.require(row.matches(), "历史队列缺失、重复或位置不符: " + q);
                Long old = row.group(1).equals("null") ? null : Long.valueOf(row.group(1));
                long min = Long.parseLong(row.group(2)), max = Long.parseLong(row.group(3));
                long start = old == null ? 0 : old;
                AgentOffsets.require((old == null ? min == 0 && max == 0 : min <= old && old <= max)
                    && (order || start == max), "历史起点或迁出队尾无法证明: " + q);
                String written = " " + group + "=" + start;
                String expectedAfter = order ? plan.get(index) : plan.get(index).replace(destination, written);
                AgentOffsets.require(expectedAfter.equals(after.get(index)), "历史立即读回不符: " + q);
                if (!order) AgentOffsets.require(apply.get(57 + index - 8).equals("verified " + q + " old=" + old + written),
                    "缺少准确的逐队列写入回执: " + q);
                sources.put(q, old);
            }
        }
        return sources;
    }
}
