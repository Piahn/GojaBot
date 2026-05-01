package main

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// MongoManager mengelola 2 koneksi MongoDB:
// - Local: group metadata, cache, settings (prefix per-group, welcome/goodbye)
// - Cloud: user data (registrasi, profil, ban status)
type MongoManager struct {
	cfg         *Config
	localClient *mongo.Client
	cloudClient *mongo.Client
	LocalDB     *mongo.Database
	CloudDB     *mongo.Database
}

func NewMongoManager(cfg *Config) *MongoManager {
	return &MongoManager{cfg: cfg}
}

func (m *MongoManager) Connect() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if m.cfg.MongoLocalURI != "" && m.cfg.MongoLocalURI != "your_mongodb_url" {
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(m.cfg.MongoLocalURI))
		if err != nil {
			return err
		}
		if err := client.Ping(ctx, nil); err != nil {
			return err
		}
		m.localClient = client
		m.LocalDB = client.Database(m.cfg.MongoLocalDB)
	}

	if m.cfg.MongoCloudURI != "" && m.cfg.MongoCloudURI != "your_mongodb_url_cloud" {
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(m.cfg.MongoCloudURI))
		if err != nil {
			return err
		}
		if err := client.Ping(ctx, nil); err != nil {
			return err
		}
		m.cloudClient = client
		m.CloudDB = client.Database(m.cfg.MongoCloudDB)
	}
	return nil
}

func (m *MongoManager) Disconnect() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.localClient != nil {
		_ = m.localClient.Disconnect(ctx)
	}
	if m.cloudClient != nil {
		_ = m.cloudClient.Disconnect(ctx)
	}
}

func (m *MongoManager) PingLocal() time.Duration {
	if m.localClient == nil {
		return -1
	}
	start := time.Now()
	err := m.localClient.Ping(context.Background(), nil)
	if err != nil {
		return -1
	}
	return time.Since(start)
}

// ─── Group Operations (Local DB) ───────────────────────────────────

func (m *MongoManager) GetGroup(jid string) (bson.M, error) {
	if m.LocalDB == nil {
		return nil, nil
	}
	var result bson.M
	err := m.LocalDB.Collection("groups").FindOne(
		context.Background(), bson.M{"jid": jid},
	).Decode(&result)
	if err == mongo.ErrNoDocuments {
		return nil, nil
	}
	return result, err
}

func (m *MongoManager) UpsertGroup(jid string, data bson.M) error {
	if m.LocalDB == nil {
		return nil
	}
	_, err := m.LocalDB.Collection("groups").UpdateOne(
		context.Background(),
		bson.M{"jid": jid},
		bson.M{"$set": data, "$setOnInsert": bson.M{"jid": jid, "createdAt": time.Now()}},
		options.Update().SetUpsert(true),
	)
	return err
}

// ─── User Operations (Cloud DB) ───────────────────────────────────

func (m *MongoManager) GetUser(jid string) (bson.M, error) {
	if m.CloudDB == nil {
		return nil, nil
	}
	var result bson.M
	err := m.CloudDB.Collection("users").FindOne(
		context.Background(), bson.M{"jid": jid},
	).Decode(&result)
	if err == mongo.ErrNoDocuments {
		return nil, nil
	}
	return result, err
}

func (m *MongoManager) UpsertUser(jid string, data bson.M) error {
	if m.CloudDB == nil {
		return nil
	}
	_, err := m.CloudDB.Collection("users").UpdateOne(
		context.Background(),
		bson.M{"jid": jid},
		bson.M{"$set": data, "$setOnInsert": bson.M{"jid": jid, "registeredAt": time.Now()}},
		options.Update().SetUpsert(true),
	)
	return err
}

func (m *MongoManager) IsUserBanned(jid string) bool {
	user, err := m.GetUser(jid)
	if err != nil || user == nil {
		return false
	}
	banned, _ := user["banned"].(bool)
	return banned
}

func (m *MongoManager) IsUserRegistered(jid string) bool {
	user, err := m.GetUser(jid)
	if err != nil || user == nil {
		return false
	}
	registered, _ := user["registered"].(bool)
	return registered
}
