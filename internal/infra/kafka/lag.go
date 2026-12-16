package kafka

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

type GroupLagReader struct {
	client    *kafkago.Client
	transport *kafkago.Transport
	topic     string
	group     string
}

func NewGroupLagReader(brokers []string, topic, group string, timeout time.Duration) (*GroupLagReader, error) {
	if len(brokers) == 0 || topic == "" || group == "" {
		return nil, errors.New("kafka brokers, topic, and consumer group are required")
	}
	if timeout <= 0 {
		return nil, errors.New("kafka request timeout must be positive")
	}
	address, err := net.ResolveTCPAddr("tcp", brokers[0])
	if err != nil {
		return nil, fmt.Errorf("resolve Kafka broker address: %w", err)
	}
	transport := &kafkago.Transport{}
	return &GroupLagReader{
		client:    &kafkago.Client{Addr: address, Timeout: timeout, Transport: transport},
		transport: transport,
		topic:     topic,
		group:     group,
	}, nil
}

func (r *GroupLagReader) ReadLag(ctx context.Context) (int64, error) {
	metadata, err := r.client.Metadata(ctx, &kafkago.MetadataRequest{Topics: []string{r.topic}})
	if err != nil {
		return 0, fmt.Errorf("read Kafka topic metadata: %w", err)
	}
	if len(metadata.Topics) != 1 || metadata.Topics[0].Error != nil {
		if len(metadata.Topics) == 1 && metadata.Topics[0].Error != nil {
			return 0, fmt.Errorf("read Kafka topic metadata: %w", metadata.Topics[0].Error)
		}
		return 0, fmt.Errorf("kafka topic %q is unavailable", r.topic)
	}
	partitions := metadata.Topics[0].Partitions
	if len(partitions) == 0 {
		return 0, fmt.Errorf("kafka topic %q has no partitions", r.topic)
	}

	coordinator, err := r.client.FindCoordinator(ctx, &kafkago.FindCoordinatorRequest{
		Key: r.group, KeyType: kafkago.CoordinatorKeyTypeConsumer,
	})
	if err != nil {
		return 0, fmt.Errorf("find Kafka consumer group coordinator: %w", err)
	}
	if coordinator.Error != nil {
		return 0, fmt.Errorf("find Kafka consumer group coordinator: %w", coordinator.Error)
	}
	if coordinator.Coordinator == nil {
		return 0, errors.New("kafka consumer group coordinator is missing")
	}
	coordinatorAddr, err := resolveBrokerAddress(coordinator.Coordinator.Host, coordinator.Coordinator.Port)
	if err != nil {
		return 0, fmt.Errorf("resolve Kafka consumer group coordinator: %w", err)
	}
	partitionIDs := make([]int, len(partitions))
	for i, partition := range partitions {
		partitionIDs[i] = partition.ID
	}
	offsets, err := r.client.OffsetFetch(ctx, &kafkago.OffsetFetchRequest{
		Addr: coordinatorAddr, GroupID: r.group, Topics: map[string][]int{r.topic: partitionIDs},
	})
	if err != nil {
		return 0, fmt.Errorf("fetch committed Kafka offsets: %w", err)
	}
	if offsets.Error != nil {
		return 0, fmt.Errorf("fetch committed Kafka offsets: %w", offsets.Error)
	}
	groupPartitions, ok := offsets.Topics[r.topic]
	if !ok {
		return 0, fmt.Errorf("committed Kafka offsets missing for topic %q", r.topic)
	}
	committed := make(map[int]int64, len(partitions))
	for _, partition := range groupPartitions {
		if partition.Error != nil {
			return 0, fmt.Errorf("fetch committed Kafka offset for partition %d: %w", partition.Partition, partition.Error)
		}
		committed[partition.Partition] = partition.CommittedOffset
	}

	var lag int64
	for _, partition := range partitions {
		if partition.Error != nil {
			return 0, fmt.Errorf("read Kafka metadata for partition %d: %w", partition.ID, partition.Error)
		}
		leader, err := resolveBrokerAddress(partition.Leader.Host, partition.Leader.Port)
		if err != nil {
			return 0, fmt.Errorf("resolve Kafka leader for partition %d: %w", partition.ID, err)
		}
		watermarks, err := r.client.ListOffsets(ctx, &kafkago.ListOffsetsRequest{
			Addr: leader,
			Topics: map[string][]kafkago.OffsetRequest{
				r.topic: {kafkago.FirstOffsetOf(partition.ID), kafkago.LastOffsetOf(partition.ID)},
			},
		})
		if err != nil {
			return 0, fmt.Errorf("read Kafka offsets for partition %d: %w", partition.ID, err)
		}
		partitionWatermarks, ok := findPartitionOffsets(watermarks, r.topic, partition.ID)
		if !ok {
			return 0, fmt.Errorf("kafka offsets missing for partition %d", partition.ID)
		}
		if partitionWatermarks.Error != nil {
			return 0, fmt.Errorf("read Kafka offsets for partition %d: %w", partition.ID, partitionWatermarks.Error)
		}
		lag += partitionLag(
			partitionWatermarks.FirstOffset,
			partitionWatermarks.LastOffset,
			committed[partition.ID],
		)
	}
	return lag, nil
}

func (r *GroupLagReader) Close() {
	r.transport.CloseIdleConnections()
}

func partitionLag(beginning, end, committed int64) int64 {
	if committed < beginning {
		committed = beginning
	}
	if end <= committed {
		return 0
	}
	return end - committed
}

func resolveBrokerAddress(host string, port int) (*net.TCPAddr, error) {
	address, err := net.ResolveTCPAddr("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, err
	}
	return address, nil
}

func findPartitionOffsets(response *kafkago.ListOffsetsResponse, topic string, partitionID int) (kafkago.PartitionOffsets, bool) {
	for _, partition := range response.Topics[topic] {
		if partition.Partition == partitionID {
			return partition, true
		}
	}
	return kafkago.PartitionOffsets{}, false
}
