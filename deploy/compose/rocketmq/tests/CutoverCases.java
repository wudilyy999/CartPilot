// 仅供独立、可丢弃的 Broker 用例。使用真实的消息、顺序 POP/ACK 和 Broker 连接。
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.UUID;
import java.util.concurrent.*;
import org.apache.rocketmq.client.ClientConfig;
import org.apache.rocketmq.client.consumer.*;
import org.apache.rocketmq.client.impl.*;
import org.apache.rocketmq.client.exception.MQBrokerException;
import org.apache.rocketmq.remoting.protocol.ResponseCode;
import org.apache.rocketmq.remoting.protocol.subscription.SubscriptionGroupConfig;
import org.apache.rocketmq.client.impl.factory.MQClientInstance;
import org.apache.rocketmq.client.producer.*;
import org.apache.rocketmq.common.*;
import org.apache.rocketmq.common.consumer.ConsumeFromWhere;
import org.apache.rocketmq.common.message.*;
import org.apache.rocketmq.remoting.protocol.header.*;
import org.apache.rocketmq.remoting.protocol.heartbeat.*;

public class CutoverCases extends AgentOffsets {
    final DefaultMQProducer producer;
    final String verified = Files.createTempFile("topics", ".txt").toString();
    final String logistics = "vc_logistics";
    final String order = "vc_order";
    final String clientId = "cutover-fixture-" + UUID.randomUUID();

    CutoverCases(MQClientAPIImpl api, DefaultMQProducer producer) throws Exception {
        super(api);
        this.producer = producer;
    }

    void deny(String mode, String reason) throws Exception {
        try {
            run(mode, verified);
        } catch (IllegalStateException e) {
            require(e.getMessage().contains(reason), "预期 " + reason + " 实际 " + e);
            System.out.println("PASS " + mode + " 拒绝 " + e.getMessage());
            return;
        }
        throw new AssertionError("错误放行 " + mode + ": " + reason);
    }

    void send(String topic, int n) throws Exception {
        for (int i = 0; i < n; i++) {
            Message message = new Message(topic, "test", ("case-" + i).getBytes(StandardCharsets.UTF_8));
            require(producer.send(message, new MessageQueue(topic, NAME, 0)).getSendStatus() == SendStatus.SEND_OK, "发送失败");
        }
    }

    void commit(String group, String topic, long position) throws Exception {
        UpdateConsumerOffsetRequestHeader h = new UpdateConsumerOffsetRequestHeader();
        h.setBrokerName(NAME);
        h.setConsumerGroup(group);
        h.setTopic(topic);
        h.setQueueId(0);
        h.setCommitOffset(position);
        api.updateConsumerOffset(BROKER, h, TIMEOUT);
    }

    long pos(String group, String topic) throws Exception {
        return offset(group, new MessageQueue(topic, NAME, 0));
    }

    MessageExt pop(String group) throws Exception {
        PopMessageRequestHeader h = new PopMessageRequestHeader();
        h.setBrokerName(NAME);
        h.setConsumerGroup(group);
        h.setTopic(logistics);
        h.setQueueId(0);
        h.setBornTime(System.currentTimeMillis());
        h.setOrder(true);
        h.setMaxMsgNums(1);
        h.setInvisibleTime(120000);
        h.setExpType("TAG");
        h.setExp("*");
        CompletableFuture<PopResult> result = new CompletableFuture<>();
        api.popMessageAsync(NAME, BROKER, h, TIMEOUT, new PopCallback() {
            public void onSuccess(PopResult r) { result.complete(r); }
            public void onException(Throwable e) { result.completeExceptionally(e); }
        });
        PopResult r = result.get(TIMEOUT, TimeUnit.MILLISECONDS);
        require(r.getPopStatus() == PopStatus.FOUND, "顺序 POP " + r.getPopStatus());
        return r.getMsgFoundList().get(0);
    }

    void ack(String group, MessageExt msg) throws Exception {
        AckMessageRequestHeader h = new AckMessageRequestHeader();
        h.setConsumerGroup(group);
        h.setTopic(logistics);
        h.setBrokerName(NAME);
        h.setQueueId(0);
        h.setOffset(msg.getQueueOffset());
        h.setExtraInfo(msg.getProperty(MessageConst.PROPERTY_POP_CK));
        CompletableFuture<AckResult> result = new CompletableFuture<>();
        api.ackMessageAsync(BROKER, TIMEOUT, new AckCallback() {
            public void onSuccess(AckResult r) { result.complete(r); }
            public void onException(Throwable e) { result.completeExceptionally(e); }
        }, h);
        require(result.get(TIMEOUT, TimeUnit.MILLISECONDS).getStatus() == AckStatus.OK, "顺序 ACK 失败");
    }

    void register(boolean legacy, String logisticsType, String logisticsTags) throws Exception {
        HeartbeatData hb = new HeartbeatData();
        hb.setClientID(clientId);
        for (String group : GROUPS) {
            ConsumerData c = new ConsumerData();
            c.setGroupName(group);
            c.setMessageModel(MessageModel.CLUSTERING);
            c.setConsumeType(ConsumeType.CONSUME_PASSIVELY);
            c.setConsumeFromWhere(ConsumeFromWhere.CONSUME_FROM_LAST_OFFSET);
            for (String topic : TOPICS) if (target(topic).equals(group) || (legacy && OLD.equals(group))) {
                SubscriptionData sub = new SubscriptionData(topic, logistics.equals(topic) ? logisticsTags : tags(topic));
                sub.setExpressionType(logistics.equals(topic) ? logisticsType : "TAG");
                c.getSubscriptionDataSet().add(sub);
            }
            hb.getConsumerDataSet().add(c);
        }
        api.sendHeartbeat(BROKER, hb, TIMEOUT);
    }

    void unregister() throws Exception {
        for (String group : GROUPS) api.unregisterClient(BROKER, clientId, null, group, TIMEOUT);
    }

    void cases() throws Exception {
        for (int id = 0; id < 8; id++)
            require(Long.valueOf(0).equals(offset(OLD, new MessageQueue(order, NAME, id))), "初始订单队列未就位: " + id);
        send(order, 1);
        run("bootstrap", verified);
        require(pos(OLD, order) == 0, "首单进入后普通引导跳过历史");
        System.out.println("PASS 八个空订单队列起点为零，首单后普通引导保留未处理消息");
        run("--rollback-stopped", verified);
        deny("bootstrap", "需要 --migrate-stopped");
        SubscriptionGroupConfig old = api.getSubscriptionGroupConfig(BROKER, OLD, TIMEOUT);
        api.deleteSubscriptionGroup(BROKER, OLD, true, TIMEOUT);
        api.createSubscriptionGroup(BROKER, old, TIMEOUT);
        send(order, 2);
        deny("--plan", "原组起点不可证明");
        commit(OLD, order, 4);
        deny("--plan", "原组起点不可证明");
        commit(OLD, order, 1);
        send(logistics, 3);
        commit(OLD, logistics, 1);
        commit(LOGISTICS, logistics, 2);
        deny("--migrate-stopped", "已有目标位点异常");
        commit(LOGISTICS, logistics, 1);

        String retry = "%RETRY%" + OLD;
        api.createTopic(BROKER, "TBW102", new TopicConfig(retry, 1, 1), TIMEOUT);
        send(retry, 1);
        deny("--migrate-stopped", "重试队列未排清");
        commit(OLD, retry, 1);
        MessageExt msg = pop(OLD);
        require(msg.getQueueOffset() == 1, "投递位点");
        deny("--migrate-stopped", "顺序 POP 尚未全部 ACK");
        ack(OLD, msg);
        require(pos(OLD, logistics) == 2, "原组 ACK 未前移");
        deny("--migrate-stopped", "已有目标位点异常");
        api.deleteSubscriptionGroup(BROKER, LOGISTICS, true, TIMEOUT);
        run("--migrate-stopped", verified);
        require(pos(LOGISTICS, logistics) == 2 && pos(OLD, order) == 1, "迁移起点或订单位点错误");
        System.out.println("PASS 停机迁移复制 2，保留队尾 3 的未投递积压及订单位点 1");

        register(true, "TAG", tags(logistics));
        deny("bootstrap", "在线订阅未按拆组布局");
        unregister();
        register(false, "TAG", "updated || delivered");
        deny("bootstrap", "在线过滤不符");
        unregister();
        register(false, "SQL92", tags(logistics));
        deny("bootstrap", "在线过滤不符");
        unregister();
        register(false, "TAG", "exception|| delivered || updated");
        run("bootstrap", verified);
        unregister();
        Process subscribers = new ProcessBuilder("/subscribers").redirectOutput(ProcessBuilder.Redirect.INHERIT)
            .redirectError(ProcessBuilder.Redirect.INHERIT).start();
        try {
            for (String group : GROUPS) {
                long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(60);
                while (true) {
                    try {
                        if (!api.getConsumerConnectionList(BROKER, group, TIMEOUT).getConnectionSet().isEmpty()) break;
                    } catch (MQBrokerException e) {
                        if (e.getResponseCode() != ResponseCode.CONSUMER_NOT_ONLINE) throw e;
                    }
                    require(subscribers.isAlive() && System.nanoTime() < until, "Go 客户端未注册: " + group);
                    Thread.sleep(250);
                }
            }
            deny("--rollback-stopped", "仍有在线消费者");
            msg = pop(LOGISTICS);
            require(msg.getQueueOffset() == 2, "新组错误起点");
            ack(LOGISTICS, msg);
            require(pos(LOGISTICS, logistics) == 3, "新组 ACK 未前移");
            int status = new ProcessBuilder("bash", "/topics.sh").inheritIO().start().waitFor();
            require(status == 0 && pos(LOGISTICS, logistics) == 3 && pos(OLD, logistics) == 2
                && pos(OLD, order) == 1, "在线重跑初始化或位点保护失败");
            System.out.println("PASS 三个正式 Go 客户端在线、真实 ACK 前移至 3 后重跑普通入口");
        } finally {
            subscribers.getOutputStream().close();
            require(subscribers.waitFor(60, TimeUnit.SECONDS) && subscribers.exitValue() == 0, "Go 客户端退出失败");
        }
        deny("--rollback-stopped", "已有目标位点异常");
        commit(LOGISTICS, logistics, 2);
        commit(OLD, logistics, 4);
        deny("--rollback-stopped", "原组起点不可证明");
        commit(OLD, logistics, 2);
        send("vc_product", 1);
        deny("--rollback-stopped", "原组起点不可证明");
        run("bootstrap", verified);
        commit(OLD, "vc_product", 0);
        deny("bootstrap", "凭据与本 Broker 旧组停机快照不一致");
        SubscriptionGroupConfig targetConfig = api.getSubscriptionGroupConfig(BROKER, LOGISTICS, TIMEOUT);
        api.deleteSubscriptionGroup(BROKER, LOGISTICS, true, TIMEOUT);
        deny("bootstrap", "凭据存在但缺少组");
        api.createSubscriptionGroup(BROKER, targetConfig, TIMEOUT);
        deny("bootstrap", "凭据对应的目标位点缺失");
        ReviewedCases.run(this);
        System.out.println("PASS 全部隔离 Broker 用例");
    }

    public static void main(String[] args) throws Exception {
        require("disposable".equals(System.getenv("CUTOVER_FIXTURE")), "仅限临时项目");
        ClientConfig cfg = new ClientConfig();
        cfg.setNamesrvAddr(NS);
        cfg.setVipChannelEnabled(false);
        MQClientInstance client = MQClientManager.getInstance().getOrCreateMQClientInstance(cfg);
        DefaultMQProducer producer = new DefaultMQProducer("cutover_fixture");
        producer.setNamesrvAddr(NS);
        producer.setVipChannelEnabled(false);
        producer.setInstanceName("fixture-producer");
        client.start();
        try {
            producer.start();
            new CutoverCases(client.getMQClientAPIImpl(), producer).cases();
        } finally {
            producer.shutdown();
            client.shutdown();
        }
    }
}
