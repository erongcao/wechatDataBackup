package wechat

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestWechatV4ProviderSessionsMessagesAndContacts(t *testing.T) {
	root := makeTestV4Backup(t)
	provider, err := CreateWechatDataProvider(root, "/User/wxid_self_ab12")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.WechatWechatDataProviderClose()
	if provider.SelfInfo.UserName != "wxid_self" {
		t.Fatalf("self name = %q", provider.SelfInfo.UserName)
	}
	if provider.ContactList.Total != 3 {
		t.Fatalf("contact count = %d", provider.ContactList.Total)
	}

	sessions, err := provider.WeChatGetSessionList(0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if sessions.Total != 2 || sessions.Rows[0].UserName != "test@chatroom" {
		t.Fatalf("unexpected sessions: %+v", sessions)
	}

	base := int64(1700000000)
	messages, err := provider.WeChatGetMessageListByTime("wxid_peer", base+10, 20, Message_Search_Forward)
	if err != nil {
		t.Fatal(err)
	}
	if messages.Total != 3 {
		t.Fatalf("merged message count = %d", messages.Total)
	}
	if messages.Rows[0].LinkInfo.Title != "Synthetic link" || messages.Rows[0].SubType != 5 {
		t.Fatalf("zstd link was not decoded: %+v", messages.Rows[0])
	}
	if messages.Rows[1].Content != "from peer" || messages.Rows[1].IsSender != 0 {
		t.Fatalf("incoming message mismatch: %+v", messages.Rows[1])
	}
	if messages.Rows[2].Content != "from self" || messages.Rows[2].IsSender != 1 {
		t.Fatalf("outgoing message mismatch: %+v", messages.Rows[2])
	}

	newer, err := provider.WeChatGetMessageListByTime("wxid_peer", base+1, 20, Message_Search_Backward)
	if err != nil || newer.Total != 1 || newer.Rows[0].Content == "from peer" {
		t.Fatalf("backward query mismatch: %+v, %v", newer, err)
	}
	dates, err := provider.WeChatGetMessageDate("wxid_peer")
	if err != nil || dates.Total != 1 {
		t.Fatalf("dates = %+v, %v", dates, err)
	}
	keyword, err := provider.WeChatGetMessageListByKeyWord("wxid_peer", base+10, "from peer", "", 20)
	if err != nil || keyword.Total != 1 {
		t.Fatalf("keyword search = %+v, %v", keyword, err)
	}
	links, err := provider.WeChatGetMessageListByType("wxid_peer", base+10, 20, "链接", Message_Search_Forward)
	if err != nil || links.Total != 1 {
		t.Fatalf("type search = %+v, %v", links, err)
	}

	groups, err := provider.WeChatGetMessageListByTime("test@chatroom", base+10, 20, Message_Search_Forward)
	if err != nil {
		t.Fatal(err)
	}
	if groups.Total != 2 || groups.Rows[1].Content != "hello group" || groups.Rows[1].UserInfo.UserName != "wxid_sender" || groups.Rows[1].IsSender != 0 {
		t.Fatalf("group sender mismatch: %+v", groups)
	}
	if groups.Rows[0].IsSender != 1 {
		t.Fatalf("own group message mismatch: %+v", groups.Rows[0])
	}
	members, err := provider.WeChatGetChatRoomUserList("test@chatroom")
	if err != nil || members.Total != 2 {
		t.Fatalf("group members = %+v, %v", members, err)
	}

	if err := provider.WeChatSetSessionLastTime(&WeChatLastTime{UserName: "wxid_peer", Timestamp: base, MessageId: "100"}); err != nil {
		t.Fatal(err)
	}
	lastTime := provider.WeChatGetSessionLastTime("wxid_peer")
	if lastTime.MessageId != "100" || lastTime.Timestamp != base {
		t.Fatalf("last time = %+v", lastTime)
	}
	if _, err := os.Stat(filepath.Join(root, "UserData.db")); err != nil {
		t.Fatal("metadata should be stored outside db_storage", err)
	}

	account, err := WechatGetAccountInfo(root, "/User/wxid_self_ab12", "wxid_self_ab12")
	if err != nil {
		t.Fatal(err)
	}
	if account.AccountName != "wxid_self_ab12" || account.NickName != "Self" {
		t.Fatalf("account info = %+v", account)
	}
}

func TestWechatV4SortSeqAcrossMessageShards(t *testing.T) {
	root := makeTestV4Backup(t)
	base := int64(1700000000)
	for _, item := range []struct {
		shard   string
		localID int64
		sortSeq int64
		content string
	}{
		{shard: "message_0.db", localID: 500, sortSeq: 500, content: "lower sequence"},
		{shard: "message_1.db", localID: 10, sortSeq: 1000, content: "higher sequence"},
	} {
		db, err := sql.Open("sqlite3", filepath.Join(root, "db_storage", "message", item.shard))
		if err != nil {
			t.Fatal(err)
		}
		insertTestV4Message(t, db, "wxid_peer", item.localID, item.localID, 1, 2, base+3, 1, []byte(item.content), 0)
		query := fmt.Sprintf("UPDATE [%s] SET sort_seq=? WHERE local_id=?", wechatV4MessageTable("wxid_peer"))
		if _, err := db.Exec(query, item.sortSeq, item.localID); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}

	provider, err := CreateWechatDataProvider(root, "/User/wxid_self_ab12")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.WechatWechatDataProviderClose()
	messages, err := provider.WeChatGetMessageListByTime("wxid_peer", base+10, 20, Message_Search_Forward)
	if err != nil {
		t.Fatal(err)
	}
	if messages.Total != 5 || messages.Rows[0].Content != "higher sequence" || messages.Rows[1].Content != "lower sequence" {
		t.Fatalf("same-second messages were not ordered by sort_seq: %+v", messages.Rows)
	}
	if _, err := provider.WechatGetUserInfoByNameOnCache("test@openim"); err != nil {
		t.Fatalf("4.x OpenIM lookup must not use the legacy nil database: %v", err)
	}
}

func TestWechatV4SelfName(t *testing.T) {
	for input, expected := range map[string]string{
		"wxid_example_ab12": "wxid_example",
		"wxid_example":      "wxid_example",
		"custom_account":    "custom_account",
		"wxid_short_zzzz":   "wxid_short_zzzz",
	} {
		if actual := wechatV4SelfName(input); actual != expected {
			t.Errorf("wechatV4SelfName(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func makeTestV4Backup(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "wxid_self_ab12")
	storage := filepath.Join(root, "db_storage")
	contactDB := createTestV4DB(t, filepath.Join(storage, "contact", "contact.db"))
	execTestV4SQL(t, contactDB, `
		CREATE TABLE contact (id INTEGER PRIMARY KEY, username TEXT UNIQUE, nick_name TEXT, remark TEXT, alias TEXT);
		CREATE TABLE chat_room (id INTEGER PRIMARY KEY, username TEXT UNIQUE);
		CREATE TABLE chatroom_member (room_id INTEGER, member_id INTEGER);
		INSERT INTO contact VALUES (1,'wxid_self','Self','','self_alias'),(2,'wxid_peer','Peer','Peer remark','peer_alias'),(3,'wxid_sender','Sender','',''),(4,'test@chatroom','Test group','','');
		INSERT INTO chat_room VALUES (1,'test@chatroom');
		INSERT INTO chatroom_member VALUES (1,1),(1,3);
	`)
	contactDB.Close()

	sessionDB := createTestV4DB(t, filepath.Join(storage, "session", "session.db"))
	execTestV4SQL(t, sessionDB, `
		CREATE TABLE SessionTable (username TEXT, summary TEXT, last_timestamp INTEGER, last_msg_type INTEGER, is_hidden INTEGER, sort_timestamp INTEGER);
		INSERT INTO SessionTable VALUES ('wxid_peer','from peer',1700000000,1,0,100),('test@chatroom','hello group',1700000002,1,0,200);
	`)
	sessionDB.Close()

	headDB := createTestV4DB(t, filepath.Join(storage, "head_image", "head_image.db"))
	execTestV4SQL(t, headDB, "CREATE TABLE head_image (username TEXT, image_buffer BLOB)")
	if _, err := headDB.Exec("INSERT INTO head_image VALUES ('wxid_self',?)", []byte{0x89, 0x50, 0x4e, 0x47}); err != nil {
		t.Fatal(err)
	}
	headDB.Close()

	base := int64(1700000000)
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	compressed := encoder.EncodeAll([]byte(`<msg><appmsg><title>Synthetic link</title><des>Description</des><url>https://example.com</url><type>5</type></appmsg></msg>`), nil)
	encoder.Close()

	shard0 := createTestV4DB(t, filepath.Join(storage, "message", "message_0.db"))
	createTestV4MessageTable(t, shard0, "wxid_peer")
	execTestV4SQL(t, shard0, "CREATE TABLE Name2Id (user_name TEXT); INSERT INTO Name2Id VALUES ('wxid_self'),('wxid_peer')")
	insertTestV4Message(t, shard0, "wxid_peer", 1, 100, 1, 1, base, 2, []byte("from self"), 0)
	insertTestV4Message(t, shard0, "wxid_peer", 3, 102, 49|(5<<32), 2, base+2, 1, compressed, 4)
	shard0.Close()

	shard1 := createTestV4DB(t, filepath.Join(storage, "message", "message_1.db"))
	createTestV4MessageTable(t, shard1, "wxid_peer")
	createTestV4MessageTable(t, shard1, "test@chatroom")
	execTestV4SQL(t, shard1, "CREATE TABLE Name2Id (user_name TEXT); INSERT INTO Name2Id VALUES ('wxid_sender'),('wxid_self'),('wxid_peer')")
	insertTestV4Message(t, shard1, "wxid_peer", 2, 101, 1, 3, base+1, 1, []byte("from peer"), 0)
	insertTestV4Message(t, shard1, "test@chatroom", 1, 200, 1, 1, base+1, 1, []byte("wxid_sender:\nhello group"), 0)
	insertTestV4Message(t, shard1, "test@chatroom", 2, 201, 1, 2, base+2, 2, []byte("own group message"), 0)
	shard1.Close()
	return root
}

func createTestV4DB(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func execTestV4SQL(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

func createTestV4MessageTable(t *testing.T, db *sql.DB, userName string) {
	t.Helper()
	execTestV4SQL(t, db, fmt.Sprintf(`CREATE TABLE [%s] (
		local_id INTEGER, server_id INTEGER, local_type INTEGER, sort_seq INTEGER,
		real_sender_id INTEGER, create_time INTEGER, origin_source INTEGER,
		message_content BLOB, WCDB_CT_message_content INTEGER
	)`, wechatV4MessageTable(userName)))
}

func insertTestV4Message(t *testing.T, db *sql.DB, userName string, localID, serverID, localType, senderID int64, createTime int64, origin int64, content []byte, compression int64) {
	t.Helper()
	query := fmt.Sprintf("INSERT INTO [%s] VALUES (?,?,?,?,?,?,?,?,?)", wechatV4MessageTable(userName))
	if _, err := db.Exec(query, localID, serverID, localType, localID, senderID, createTime, origin, content, compression); err != nil {
		t.Fatal(err)
	}
}
