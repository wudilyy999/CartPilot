// 使用 5.3.3 镜像自带的 SDK。所有位点请求直接发给同一台已验证的主 Broker。
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.nio.file.Files;
import java.security.MessageDigest;
import java.nio.file.Paths;
import java.util.*;

import com.alibaba.fastjson.JSON;
import com.alibaba.fastjson.JSONObject;
import org.apache.rocketmq.remoting.protocol.body.ConsumerConnection;
import org.apache.rocketmq.remoting.protocol.heartbeat.SubscriptionData;
import org.apache.rocketmq.client.ClientConfig;
import org.apache.rocketmq.client.exception.MQBrokerException;
import org.apache.rocketmq.client.impl.MQClientAPIImpl;
import org.apache.rocketmq.client.impl.MQClientManager;
import org.apache.rocketmq.client.impl.factory.MQClientInstance;
import org.apache.rocketmq.common.KeyBuilder;
import org.apache.rocketmq.common.TopicConfig;
import org.apache.rocketmq.common.message.MessageQueue;
import org.apache.rocketmq.remoting.protocol.ResponseCode;
import org.apache.rocketmq.remoting.protocol.admin.OffsetWrapper;
import org.apache.rocketmq.remoting.protocol.admin.TopicOffset;
import org.apache.rocketmq.remoting.protocol.body.ClusterInfo;
import org.apache.rocketmq.remoting.protocol.header.QueryConsumerOffsetRequestHeader;
import org.apache.rocketmq.remoting.protocol.header.UpdateConsumerOffsetRequestHeader;
import org.apache.rocketmq.remoting.protocol.route.BrokerData;
import org.apache.rocketmq.remoting.protocol.subscription.SubscriptionGroupConfig;

public class AgentOffsets {
    static final String NS = "rocketmq-namesrv:9876", BROKER = "rocketmq-broker:10911", NAME = "broker-a";
    static final String OLD = "cg_agent_trigger", LOGISTICS = "cg_agent_logistics", SIGNALS = "cg_agent_signals";
    static final List<String> TOPICS = Arrays.asList("vc_order", "vc_logistics", "vc_product", "vc_coupon",
        "vc_stock", "vc_review", "vc_aftersale");
    static final List<String> GROUPS = Arrays.asList(OLD, LOGISTICS, SIGNALS);
    static final String SEAL = "vc_agent_cutover_v2_";
    static final Path ORDER_INFO = Paths.get("/broker-store/config/consumerOrderInfo.json");
    static final int TIMEOUT = 5000;
    final MQClientAPIImpl api;

    AgentOffsets(MQClientAPIImpl api) { this.api = api; }

    static void require(boolean valid, String message) {
        if (!valid) throw new IllegalStateException(message);
    }

    void verifyBroker(boolean bootstrap) throws Exception {
        ClusterInfo info = api.getBrokerClusterInfo(TIMEOUT);
        // Proxy 端口就绪可能早于首次路由注册。仅在引导且整个路由表为空时等待。
        for (int attempt = 0; bootstrap && info.getBrokerAddrTable().isEmpty() && attempt < 30; attempt++) {
            if (attempt == 0) System.err.println("等待 NameServer 注册首台 Broker（最多 30 次）");
            Thread.sleep(1000);
            info = api.getBrokerClusterInfo(TIMEOUT);
        }
        require(info.getClusterAddrTable().size() == 1
            && Collections.singleton(NAME).equals(info.getClusterAddrTable().get("DefaultCluster"))
            && info.getBrokerAddrTable().size() == 1, "需要 Compose 的单主 broker-a；请检查路由和项目网络");
        BrokerData data = info.getBrokerAddrTable().get(NAME);
        String address = data.getBrokerAddrs().get(0L);
        require(address != null && data.getBrokerAddrs().size() == 1, "主 Broker 缺失或拓扑不受支持");
        String[] parts = address.split(":");
        require(parts.length == 2 && new InetSocketAddress(parts[0], Integer.parseInt(parts[1]))
            .equals(new InetSocketAddress("rocketmq-broker", 10911)), "NameServer 路由与本项目 Broker 不符: " + address);
        Properties broker = api.getBrokerConfig(BROKER, TIMEOUT);
        require(NAME.equals(broker.getProperty("brokerName")) && "0".equals(broker.getProperty("brokerId"))
            && "DefaultCluster".equals(broker.getProperty("brokerClusterName")), "直连 Broker 身份不符");
        require("false".equals(broker.getProperty("popConsumerKVServiceEnable")), "需要 5.3.3 文件式顺序 POP 状态");
        require("V5_3_3".equals(api.getBrokerRuntimeInfo(BROKER, TIMEOUT).getTable().get("brokerVersionDesc")),
            "需要 RocketMQ 5.3.3");
    }

    // 与 services/agent.TriggerGroups 的在线订阅合同一致；真实 Go 客户端在隔离用例中复核。
    static String tags(String topic) {
        switch (topic) {
            case "vc_order": return "completed || closed";
            case "vc_logistics": return "updated || delivered || exception";
            case "vc_product": return "price_changed";
            case "vc_coupon": return "template_activated";
            case "vc_stock": return "low || restocked";
            case "vc_review": return "created";
            case "vc_aftersale": return "opened";
            default: throw new IllegalArgumentException(topic);
        }
    }

    static Set<String> tagSet(String expression) {
        return new HashSet<>(Arrays.asList(expression.trim().split("\\s*\\|\\|\\s*", -1)));
    }

    void checkConnections(boolean onlineAllowed) throws Exception {
        for (String group : GROUPS) {
            try {
                ConsumerConnection conn = api.getConsumerConnectionList(BROKER, group, TIMEOUT);
                if (conn.getConnectionSet().isEmpty()) continue;
                require(onlineAllowed, group + " 仍有在线消费者，需停止全部副本");
                Set<String> subscribed = new HashSet<>(conn.getSubscriptionTable().keySet());
                subscribed.remove("%RETRY%" + group);
                Set<String> expected = new HashSet<>();
                for (String topic : TOPICS) if (target(topic).equals(group)) expected.add(topic);
                require(subscribed.equals(expected), group + " 在线订阅未按拆组布局运行: " + subscribed);
                for (String topic : expected) {
                    SubscriptionData sub = conn.getSubscriptionTable().get(topic);
                    require("TAG".equals(sub.getExpressionType()) && !sub.isClassFilterMode()
                        && sub.getSubString() != null && tagSet(tags(topic)).equals(tagSet(sub.getSubString())),
                        group + "/" + topic + " 在线过滤不符: " + sub.getExpressionType() + " " + sub.getSubString());
                }
            } catch (MQBrokerException e) {
                if (e.getResponseCode() != ResponseCode.CONSUMER_NOT_ONLINE) throw e;
            }
        }
    }

    Long offset(String group, MessageQueue q) throws Exception {
        QueryConsumerOffsetRequestHeader request = new QueryConsumerOffsetRequestHeader();
        request.setConsumerGroup(group);
        request.setTopic(q.getTopic());
        request.setQueueId(q.getQueueId());
        request.setBrokerName(NAME);
        request.setSetZeroIfNotFound(false);
        try {
            return api.queryConsumerOffset(BROKER, request, TIMEOUT);
        } catch (MQBrokerException e) {
            if (e.getResponseCode() == ResponseCode.QUERY_NOT_FOUND) return null;
            throw e;
        }
    }

    Set<String> retryTopics(String group, List<String> topics) {
        Set<String> retries = new LinkedHashSet<>();
        retries.add("%RETRY%" + group);
        for (String topic : topics) {
            retries.add(KeyBuilder.buildPopRetryTopicV1(topic, group));
            retries.add(KeyBuilder.buildPopRetryTopicV2(topic, group));
        }
        return retries;
    }

    void checkDrain(String group, Map<String, TopicConfig> topics) throws Exception {
        List<String> moved = movedTopics(group);
        Set<String> retries = retryTopics(group, moved);
        Set<String> inspected = new LinkedHashSet<>(moved);
        inspected.addAll(retries);
        inspected.retainAll(topics.keySet());
        Map<MessageQueue, OffsetWrapper> stats = api.getConsumeStats(BROKER, group,
            new ArrayList<>(inspected), TIMEOUT).getOffsetTable();
        for (String topic : inspected) {
            for (int id = 0; id < topics.get(topic).getReadQueueNums(); id++) {
                MessageQueue q = new MessageQueue(topic, NAME, id);
                OffsetWrapper row = stats.get(q);
                require(row != null && row.getPullOffset() == row.getConsumerOffset(), "在途投递未排清或缺少统计: " + q);
                if (retries.contains(topic)) require(row.getBrokerOffset() == row.getConsumerOffset(),
                    "重试队列未排清: " + q);
            }
        }
    }

    // Broker 每 10 秒持久化顺序 POP 的投递列表和 ACK 位图。读取确认离线后生成的快照；
    // 即使不可见时间已经到期，仍须对账尚未 ACK 的投递。只读挂载与 Broker 使用同一命名卷。
    void checkOrderInfo(long stoppedAt, List<String> inspectedGroups) throws Exception {
        long deadline = System.nanoTime() + 30_000_000_000L;
        while (!Files.exists(ORDER_INFO) || Files.getLastModifiedTime(ORDER_INFO).toMillis() <= stoppedAt) {
            require(System.nanoTime() < deadline, "等待 Broker 刷新顺序 POP 快照超时");
            Thread.sleep(250);
        }
        JSONObject table = JSON.parseObject(new String(Files.readAllBytes(ORDER_INFO), StandardCharsets.UTF_8))
            .getJSONObject("table");
        require(table != null, "缺少顺序 POP 快照表");
        for (String group : inspectedGroups) {
            List<String> moved = movedTopics(group);
            Set<String> inspected = retryTopics(group, moved);
            inspected.addAll(moved);
            for (String topic : inspected) {
                JSONObject queues = table.getJSONObject(topic + "@" + group);
                if (queues == null) continue;
                for (Map.Entry<?, ?> queue : queues.entrySet()) {
                    JSONObject info = (JSONObject) queue.getValue();
                    int count = info.getJSONArray("o").size();
                    require(count > 0 && count <= 64 && info.getLongValue("cm") == (-1L >>> (64 - count)),
                        "顺序 POP 尚未全部 ACK: " + group + "/" + topic + "/" + queue.getKey());
                }
            }
        }
    }

    static List<String> movedTopics(String group) {
        List<String> moved = new ArrayList<>();
        for (String topic : TOPICS.subList(1, TOPICS.size())) {
            if (OLD.equals(group) || target(topic).equals(group)) moved.add(topic);
        }
        return moved;
    }

    // 名称摘要覆盖有序的 topic/broker/queue、目标组以及旧提交值（含 null）。
    // 禁用消费的凭据组只在同一 Broker 的最终离线检查通过后创建。
    String seal(Map<MessageQueue, Long> sources) throws Exception {
        MessageDigest digest = MessageDigest.getInstance("SHA-256");
        for (Map.Entry<MessageQueue, Long> entry : sources.entrySet()) {
            MessageQueue q = entry.getKey();
            if (q.getTopic().equals("vc_order")) continue;
            String row = NAME + "/" + q.getTopic() + "/" + q.getQueueId() + "/" + target(q.getTopic()) + "=" + entry.getValue() + "\n";
            digest.update(row.getBytes(StandardCharsets.UTF_8));
        }
        return SEAL + Base64.getUrlEncoder().withoutPadding().encodeToString(digest.digest());
    }

    static String type(String topic) {
        return Arrays.asList("vc_logistics", "vc_order", "vc_aftersale").contains(topic) ? "FIFO" : "NORMAL";
    }

    void run(String mode, String verifiedTopics) throws Exception {
        verifyBroker(mode.equals("bootstrap"));
        Map<String, TopicConfig> topics = api.getAllTopicConfig(BROKER, TIMEOUT).getTopicConfigTable();
        Map<String, SubscriptionGroupConfig> groups = api.getAllSubscriptionGroup(BROKER, TIMEOUT).getSubscriptionGroupTable();
        boolean prior = groups.containsKey(OLD);
        require(prior || (!groups.containsKey(LOGISTICS) && !groups.containsKey(SIGNALS)), "原组缺失但已有拆分目标组");
        boolean plan = mode.equals("--plan");
        boolean rollback = mode.equals("--rollback-stopped");
        List<String> seals = new ArrayList<>();
        for (String name : groups.keySet()) if (name.startsWith(SEAL)) seals.add(name);
        boolean certified = !seals.isEmpty();
        require(seals.size() <= 1 && (!certified || !groups.get(seals.get(0)).isConsumeEnable()), "迁移凭据异常");
        boolean adopt = mode.equals("--adopt-reviewed");
        Map<MessageQueue, Long> historical = adopt ? LegacyReceipt.read(Paths.get("/cutover-evidence"),
            System.getenv("CUTOVER_PROJECT"), System.getenv("CUTOVER_REVIEW_SHA256")) : Collections.emptyMap();
        boolean witnessed = certified || adopt;
        boolean online = adopt || (certified && mode.equals("bootstrap"));
        checkConnections(online);
        long stoppedAt = System.currentTimeMillis();
        for (String group : GROUPS) {
            SubscriptionGroupConfig cfg = groups.get(group);
            require(!witnessed || cfg != null, "凭据存在但缺少组: " + group);
            require(cfg == null || (cfg.isConsumeEnable() && cfg.isConsumeMessageOrderly() && cfg.getRetryMaxTimes() == 16),
                group + " 已有配置不匹配，检查顺序消费、启用状态和重试次数");
        }

        // 全量预检后再写。未提交的队列只在 [0,0] 时可以证明从零开始安全。
        Map<MessageQueue, Long> starts = new LinkedHashMap<>();
        List<MessageQueue> emptyOrders = new ArrayList<>();
        Map<MessageQueue, Long> sources = new LinkedHashMap<>();
        Map<MessageQueue, Long> existing = new LinkedHashMap<>();
        for (String topic : TOPICS) {
            TopicConfig cfg = topics.get(topic);
            require(cfg != null || !prior, "原组已存在但缺少主题 " + topic + "；核对主题删除/路由历史后人工处理");
            Map<MessageQueue, TopicOffset> stats = Collections.emptyMap();
            if (cfg != null) {
                require(cfg.getTopicMessageType().name().equals(type(topic))
                    && cfg.getReadQueueNums() == 8 && cfg.getWriteQueueNums() == 8
                    && api.getTopicConfig(BROKER, topic, TIMEOUT).getMappingDetail() == null,
                    "需要基线的普通物理队列布局和消息类型: " + topic);
                stats = api.getTopicStatsInfo(BROKER, topic, TIMEOUT).getOffsetTable();
                require(stats.size() == 8, "队列数不符: " + topic);
            } else {
                System.out.println("待创建主题 " + topic);
            }
            for (int id = 0; id < 8; id++) {
                MessageQueue q = new MessageQueue(topic, NAME, id);
                Long source = offset(OLD, q);
                Long dest = topic.equals("vc_order") ? null : offset(target(q.getTopic()), q);
                // 在线位点可能在批量读取队尾后增长；仅对超过旧上界的队列重新取界。
                TopicOffset range = stats.get(q);
                require(cfg == null || range != null, "Broker 统计缺少队列 " + q);
                if (online && ((source != null && source > range.getMaxOffset())
                    || (dest != null && dest > range.getMaxOffset()))) {
                    range = api.getTopicStatsInfo(BROKER, topic, TIMEOUT).getOffsetTable().get(q);
                    require(range != null, "Broker 统计缺少队列 " + q);
                }
                long min = range == null ? 0 : range.getMinOffset();
                long max = range == null ? 0 : range.getMaxOffset();
                require(prior || (source == null && min == 0 && max == 0),
                    "缺少原组但存在消费或消息历史: " + q);
                sources.put(q, source);
                boolean safeSource = source == null ? min == 0 && max == 0 : min <= source && source <= max;
                require(safeSource || (witnessed && !rollback && !topic.equals("vc_order")),
                    "原组起点不可证明: " + q + " old=" + source + " range=[" + min + "," + max + "]");
                if (adopt) {
                    Long previous = historical.get(q);
                    if (topic.equals("vc_order"))
                        require(previous == null || (source != null && source >= previous), "订单提交低于停机记录: " + q);
                    else require(Objects.equals(source, previous), "原组迁出位点与停机记录不符: " + q);
                }
                if (topic.equals("vc_order")) {
                    if (source == null) {
                        require(!online && !rollback, "订单缺少显式零起点，需要 --migrate-stopped: " + q);
                        emptyOrders.add(q);
                    }
                    System.out.printf("%s old=%s range=[%d,%d] %s%n", q, source, min, max, source == null ? "待补零" : "保留");
                    continue;
                }
                String group = target(q.getTopic());
                long start = source == null ? 0 : source;
                System.out.printf("%s old=%s %s=%s range=[%d,%d]%n", q, source, group, dest, min, max);
                require(!witnessed || dest != null, "凭据对应的目标位点缺失: " + q);
                require(dest == null || (groups.containsKey(group) && cfg != null && min <= dest && dest <= max
                    && (witnessed && !rollback ? dest >= start : dest == start)), "已有目标位点异常，需人工核对: " + q);
                if (dest != null) {
                    existing.put(q, dest);
                    continue;
                }
                starts.put(q, start);
            }
        }
        if (!emptyOrders.isEmpty()) System.out.printf("另有 %d 个原组空订单队列须建立零起点%n", emptyOrders.size());
        System.out.printf("待初始化 %d 个队列，保留 %d 个已有目标位点%n", starts.size(), existing.size());
        String proof = seal(sources);
        require(!certified || seals.get(0).equals(proof), "凭据与本 Broker 旧组停机快照不一致");
        require(!rollback || certified, "回滚需要本次迁移凭据");
        if (prior) checkDrain(OLD, topics);
        if (prior) {
            List<String> inspect = online ? Collections.singletonList(OLD) : GROUPS;
            checkOrderInfo(stoppedAt, inspect);
            Map<String, TopicConfig> current = api.getAllTopicConfig(BROKER, TIMEOUT).getTopicConfigTable();
            for (String group : inspect) if (groups.containsKey(group)) checkDrain(group, current);
        }
        checkConnections(online);
        if (online) {
            if (adopt && !certified) issueSeal(proof);
            Files.write(Paths.get(verifiedTopics), TOPICS);
            System.out.println("已核对停机迁移凭据、在线订阅及全部 48 个目标位点");
            return;
        }
        if (plan) return;
        if (rollback) {
            api.deleteSubscriptionGroup(BROKER, proof, false, TIMEOUT);
            require(!api.getAllSubscriptionGroup(BROKER, TIMEOUT).getSubscriptionGroupTable().containsKey(proof),
                "撤销迁移凭据失败");
            System.out.println("回滚起点与 ACK 已核验，已撤销迁移凭据，保持生产冻结直至旧订阅就绪");
            return;
        }
        require(!prior || mode.equals("--migrate-stopped"), "已有环境无停机迁移凭据，需要 --migrate-stopped");
        for (String topic : TOPICS) {
            if (topics.containsKey(topic)) continue;
            TopicConfig cfg = new TopicConfig(topic, 8, 8);
            cfg.setAttributes(Collections.singletonMap("+message.type", type(topic)));
            api.createTopic(BROKER, "TBW102", cfg, TIMEOUT);
            TopicConfig created = api.getTopicConfig(BROKER, topic, TIMEOUT);
            require(created.getTopicMessageType().name().equals(type(topic)) && created.getReadQueueNums() == 8
                && created.getWriteQueueNums() == 8, "新主题读回不符: " + topic);
        }
        for (String group : GROUPS) {
            if (groups.containsKey(group)) continue;
            SubscriptionGroupConfig cfg = new SubscriptionGroupConfig();
            cfg.setGroupName(group);
            cfg.setConsumeMessageOrderly(true);
            cfg.setRetryMaxTimes(16);
            api.createSubscriptionGroup(BROKER, cfg, TIMEOUT);
            SubscriptionGroupConfig created = api.getSubscriptionGroupConfig(BROKER, group, TIMEOUT);
            require(created.isConsumeEnable() && created.isConsumeMessageOrderly() && created.getRetryMaxTimes() == 16,
                "新组读回不符: " + group);
        }
        // 只有通过停机预检的首次空订单队列才进入写集，已有订单位点始终只读。
        for (MessageQueue q : emptyOrders) starts.put(q, 0L);
        for (Map.Entry<MessageQueue, Long> entry : starts.entrySet()) {
            MessageQueue q = entry.getKey();
            String group = target(q.getTopic());
            require(Objects.equals(sources.get(q), offset(OLD, q)) && offset(group, q) == null,
                "位点在预检后发生变化；保持停机并复核: " + q);
            TopicOffset range = api.getTopicStatsInfo(BROKER, q.getTopic(), TIMEOUT).getOffsetTable().get(q);
            long start = entry.getValue();
            require(range != null && range.getMinOffset() <= start && start <= range.getMaxOffset()
                && (sources.get(q) != null || range.getMaxOffset() == 0), "队列范围在预检后变化: " + q);
            UpdateConsumerOffsetRequestHeader request = new UpdateConsumerOffsetRequestHeader();
            request.setTopic(q.getTopic());
            request.setBrokerName(NAME);
            request.setQueueId(q.getQueueId());
            request.setConsumerGroup(group);
            request.setCommitOffset(start);
            api.updateConsumerOffset(BROKER, request, TIMEOUT);
            if (group.equals(OLD)) sources.put(q, start);  // 最终签发凭据前逐队列读回零。
        }
        checkConnections(false);
        existing.putAll(starts);
        for (MessageQueue q : sources.keySet()) {
            require(Objects.equals(sources.get(q), offset(OLD, q)), "原组位点变化: " + q);
            if (q.getTopic().equals("vc_order")) continue;
            Long actual = offset(target(q.getTopic()), q);
            require(existing.get(q).equals(actual), "目标位点最终读回不符: " + q);
            System.out.printf("verified %s old=%s %s=%d%n", q, sources.get(q), target(q.getTopic()), actual);
        }
        Map<String, TopicConfig> currentTopics = api.getAllTopicConfig(BROKER, TIMEOUT).getTopicConfigTable();
        for (String group : GROUPS) checkDrain(group, currentTopics);
        checkConnections(false);
        if (!certified) issueSeal(proof);
        Files.write(Paths.get(verifiedTopics), TOPICS);
        System.out.println("已逐队列核验六个主题的目标位点");
    }

    void issueSeal(String proof) throws Exception {
        SubscriptionGroupConfig marker = new SubscriptionGroupConfig();
        marker.setGroupName(proof);
        marker.setConsumeEnable(false);
        api.createSubscriptionGroup(BROKER, marker, TIMEOUT);
        require(!api.getSubscriptionGroupConfig(BROKER, proof, TIMEOUT).isConsumeEnable(), "凭据读回失败");
    }

    static String target(String topic) {
        if (topic.equals("vc_order")) return OLD;
        return topic.equals("vc_logistics") ? LOGISTICS : SIGNALS;
    }

    public static void main(String[] args) throws Exception {
        ClientConfig cfg = new ClientConfig();
        cfg.setNamesrvAddr(NS);
        cfg.setVipChannelEnabled(false);
        MQClientInstance client = MQClientManager.getInstance().getOrCreateMQClientInstance(cfg);
        client.start();
        try {
            new AgentOffsets(client.getMQClientAPIImpl()).run(args[0], args[1]);
        } finally {
            client.shutdown();
        }
    }
}
