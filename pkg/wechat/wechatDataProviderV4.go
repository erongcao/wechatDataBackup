package wechat

import (
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

type wechatV4MessageDB struct {
	path   string
	db     *sql.DB
	tables map[string]bool
	names  map[int64]string
}

type wechatV4MessageSource struct {
	shard *wechatV4MessageDB
	table string
}

type wechatV4Data struct {
	provider    *WechatDataProvider
	accountName string
	selfName    string
	contactDB   *sql.DB
	sessionDB   *sql.DB
	headDB      *sql.DB
	messageDBs  []*wechatV4MessageDB
	decoder     *zstd.Decoder
	decoderMtx  sync.Mutex

	sourceMtx   sync.Mutex
	sourceCache map[string][]wechatV4MessageSource
}

func isWechatV4Backup(resPath string) bool {
	storage := filepath.Join(resPath, "db_storage")
	if _, err := os.Stat(filepath.Join(storage, "contact", "contact.db")); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(storage, "session", "session.db"))
	return err == nil
}

func createWechatV4DataProvider(resPath, prefixRes string) (*WechatDataProvider, error) {
	provider := &WechatDataProvider{
		resPath:       resPath,
		prefixResPath: prefixRes,
		msgDBs:        make([]*wechatMsgDB, 0),
		userInfoMap:   make(map[string]WeChatUserInfo),
	}
	accountName := filepath.Base(filepath.Clean(resPath))
	v4 := &wechatV4Data{
		provider:    provider,
		accountName: accountName,
		selfName:    wechatV4SelfName(accountName),
		sourceCache: make(map[string][]wechatV4MessageSource),
	}
	provider.v4 = v4
	var err error
	v4.contactDB, err = openWechatV4DB(filepath.Join(resPath, "db_storage", "contact", "contact.db"))
	if err != nil {
		v4.close()
		return provider, err
	}
	v4.sessionDB, err = openWechatV4DB(filepath.Join(resPath, "db_storage", "session", "session.db"))
	if err != nil {
		v4.close()
		return provider, err
	}
	headPath := filepath.Join(resPath, "db_storage", "head_image", "head_image.db")
	if _, err := os.Stat(headPath); err == nil {
		v4.headDB, _ = openWechatV4DB(headPath)
	}
	v4.decoder, _ = zstd.NewReader(nil)
	if err := v4.loadMessageDBs(); err != nil {
		v4.close()
		return provider, err
	}
	// Keep application bookmarks/read positions outside WeChat's own schema.
	provider.userData = openUserDataDB(filepath.Join(resPath, "UserData.db"))
	if provider.userData == nil {
		v4.close()
		return provider, errors.New("create WeChat 4.x metadata database failed")
	}
	provider.SelfInfo, _ = v4.getUserInfo(v4.selfName)
	provider.userInfoMap[v4.selfName] = *provider.SelfInfo
	provider.ContactList, err = v4.getAllContacts()
	if err != nil {
		v4.close()
		return provider, err
	}
	sort.Sort(byName(provider.ContactList.Users))
	log.Printf("WeChat 4.x account %s: %d contacts, %d message shards", accountName, provider.ContactList.Total, len(v4.messageDBs))
	return provider, nil
}

func openWechatV4DB(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: absolute}).String() + "?mode=ro"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&count); err != nil {
		db.Close()
		return nil, fmt.Errorf("open WeChat 4.x database %s: %w", path, err)
	}
	return db, nil
}

func (v *wechatV4Data) close() {
	for _, db := range []*sql.DB{v.contactDB, v.sessionDB, v.headDB} {
		if db != nil {
			_ = db.Close()
		}
	}
	for _, shard := range v.messageDBs {
		if shard.db != nil {
			_ = shard.db.Close()
		}
	}
	if v.decoder != nil {
		v.decoder.Close()
	}
	v.contactDB, v.sessionDB, v.headDB = nil, nil, nil
	v.messageDBs = nil
}

func (v *wechatV4Data) loadMessageDBs() error {
	messageRoot := filepath.Join(v.provider.resPath, "db_storage", "message")
	patterns := []string{"message_*.db", "biz_message_*.db"}
	seen := make(map[string]bool)
	for _, pattern := range patterns {
		paths, err := filepath.Glob(filepath.Join(messageRoot, pattern))
		if err != nil {
			return err
		}
		sort.Strings(paths)
		for _, path := range paths {
			if seen[path] {
				continue
			}
			seen[path] = true
			db, err := openWechatV4DB(path)
			if err != nil {
				log.Println(err)
				continue
			}
			shard := &wechatV4MessageDB{path: path, db: db, tables: make(map[string]bool), names: make(map[int64]string)}
			rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'Msg_%'")
			if err == nil {
				for rows.Next() {
					var name string
					if rows.Scan(&name) == nil {
						shard.tables[name] = true
					}
				}
				rows.Close()
			}
			rows, err = db.Query("SELECT rowid, user_name FROM Name2Id")
			if err == nil {
				for rows.Next() {
					var id int64
					var name string
					if rows.Scan(&id, &name) == nil {
						shard.names[id] = name
					}
				}
				rows.Close()
			}
			v.messageDBs = append(v.messageDBs, shard)
		}
	}
	return nil
}

func wechatV4SelfName(accountName string) string {
	if !strings.HasPrefix(accountName, "wxid_") {
		return accountName
	}
	lastUnderscore := strings.LastIndex(accountName, "_")
	if lastUnderscore <= len("wxid_") || len(accountName)-lastUnderscore-1 != 4 {
		return accountName
	}
	if _, err := hex.DecodeString(accountName[lastUnderscore+1:]); err != nil {
		return accountName
	}
	return accountName[:lastUnderscore]
}

func wechatV4MessageTable(userName string) string {
	digest := md5.Sum([]byte(userName))
	return "Msg_" + hex.EncodeToString(digest[:])
}

func (v *wechatV4Data) getUserInfo(name string) (*WeChatUserInfo, error) {
	info := &WeChatUserInfo{UserName: name, IsGroup: strings.HasSuffix(name, "@chatroom")}
	if name == "" {
		return info, nil
	}
	err := v.contactDB.QueryRow("SELECT username, IFNULL(alias,''), IFNULL(remark,''), IFNULL(nick_name,'') FROM contact WHERE username=?", name).Scan(&info.UserName, &info.Alias, &info.ReMark, &info.NickName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return info, err
	}
	if info.UserName == "" {
		info.UserName = name
	}
	if info.NickName == "" && errors.Is(err, sql.ErrNoRows) && name == v.selfName {
		info.NickName = v.accountName
	}
	v.addLocalHeadImage(info)
	return info, nil
}

func (v *wechatV4Data) addLocalHeadImage(info *WeChatUserInfo) {
	if v.headDB == nil || info.UserName == "" {
		return
	}
	name := info.UserName
	if strings.ContainsAny(name, "/\\") {
		digest := sha256.Sum256([]byte(name))
		name = hex.EncodeToString(digest[:])
	}
	filename := name + ".headimg"
	localPath := filepath.Join(v.provider.resPath, "FileStorage", "HeadImage", filename)
	if _, err := os.Stat(localPath); err == nil {
		info.LocalHeadImgUrl = resourceURL(v.provider.prefixResPath, "FileStorage", "HeadImage", filename)
		return
	}
	var image []byte
	if err := v.headDB.QueryRow("SELECT image_buffer FROM head_image WHERE username=?", info.UserName).Scan(&image); err != nil || len(image) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return
	}
	if err := os.WriteFile(localPath, image, 0600); err == nil {
		info.LocalHeadImgUrl = resourceURL(v.provider.prefixResPath, "FileStorage", "HeadImage", filename)
	}
}

func (v *wechatV4Data) getAllContacts() (*WeChatContactList, error) {
	list := &WeChatContactList{Users: make([]WeChatContact, 0)}
	rows, err := v.contactDB.Query("SELECT username FROM contact WHERE IFNULL(nick_name,'')!='' OR IFNULL(remark,'')!='' OR username LIKE '%@chatroom' ORDER BY username")
	if err != nil {
		return list, err
	}
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && name != "" && name != v.selfName {
			names = append(names, name)
		}
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return list, rowsErr
	}
	// Each database is limited to one connection. Finish the list query before
	// looking up individual contacts on that same connection.
	for _, name := range names {
		info, err := v.getUserInfo(name)
		if err != nil {
			continue
		}
		contact := WeChatContact{WeChatUserInfo: *info, QuanPin: info.NickName, RemarkQuanPin: info.ReMark}
		list.Users = append(list.Users, contact)
		list.Total++
	}
	return list, nil
}

func (v *wechatV4Data) getSessionList(pageIndex, pageSize int) (*WeChatSessionList, error) {
	list := &WeChatSessionList{Rows: make([]WeChatSession, 0)}
	if pageIndex < 0 || pageSize <= 0 {
		return list, nil
	}
	rows, err := v.sessionDB.Query("SELECT username, IFNULL(summary,''), IFNULL(last_timestamp,0), IFNULL(last_msg_type,0) FROM SessionTable WHERE IFNULL(is_hidden,0)=0 ORDER BY sort_timestamp DESC, last_timestamp DESC LIMIT ? OFFSET ?", pageSize, pageIndex*pageSize)
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, summary string
		var timestamp uint64
		var messageType int
		if err := rows.Scan(&name, &summary, &timestamp, &messageType); err != nil || name == "" {
			continue
		}
		if timestamp > 1000000000000 {
			timestamp /= 1000
		}
		info, err := v.provider.WechatGetUserInfoByNameOnCache(name)
		if err != nil {
			continue
		}
		nickName := info.ReMark
		if nickName == "" {
			nickName = info.NickName
		}
		list.Rows = append(list.Rows, WeChatSession{
			UserName: name,
			NickName: nickName,
			Content:  systemMsgParse(messageType, summary),
			UserInfo: *info,
			Time:     timestamp,
			IsGroup:  strings.HasSuffix(name, "@chatroom"),
		})
		list.Total++
	}
	return list, rows.Err()
}

func (v *wechatV4Data) messageSources(userName string) []wechatV4MessageSource {
	v.sourceMtx.Lock()
	defer v.sourceMtx.Unlock()
	if sources, ok := v.sourceCache[userName]; ok {
		return sources
	}
	table := wechatV4MessageTable(userName)
	sources := make([]wechatV4MessageSource, 0)
	for _, shard := range v.messageDBs {
		if shard.tables[table] {
			sources = append(sources, wechatV4MessageSource{shard: shard, table: table})
		}
	}
	v.sourceCache[userName] = sources
	return sources
}

func (v *wechatV4Data) getMessageListByTime(userName string, timestamp int64, pageSize int, direction Message_Search_Direction) (*WeChatMessageList, error) {
	list := &WeChatMessageList{Rows: make([]WeChatMessage, 0)}
	if userName == "" || pageSize <= 0 {
		return list, nil
	}
	for _, source := range v.messageSources(userName) {
		comparison, order := "<=", "DESC"
		if direction == Message_Search_Backward {
			comparison, order = ">", "ASC"
		}
		query := fmt.Sprintf("SELECT local_id, IFNULL(server_id,0), local_type, IFNULL(sort_seq,0), IFNULL(real_sender_id,0), create_time, IFNULL(origin_source,0), IFNULL(message_content,''), IFNULL(WCDB_CT_message_content,0) FROM [%s] WHERE create_time%s? ORDER BY create_time %s, sort_seq %s, local_id %s LIMIT ?", source.table, comparison, order, order, order)
		rows, err := source.shard.db.Query(query, timestamp, pageSize)
		if err != nil {
			return list, fmt.Errorf("query %s: %w", source.shard.path, err)
		}
		for rows.Next() {
			var localID, serverID, localType, sortSeq, senderID, createTime, originSource, compression int64
			var content []byte
			if err := rows.Scan(&localID, &serverID, &localType, &sortSeq, &senderID, &createTime, &originSource, &content, &compression); err != nil {
				rows.Close()
				return list, err
			}
			message, err := v.convertMessage(userName, source.shard, localID, serverID, localType, sortSeq, senderID, createTime, originSource, content, compression)
			if err != nil {
				log.Printf("decode WeChat 4.x message %s/%d: %v", source.shard.path, localID, err)
				continue
			}
			list.Rows = append(list.Rows, *message)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return list, err
		}
		rows.Close()
	}
	sort.SliceStable(list.Rows, func(i, j int) bool {
		left, right := list.Rows[i], list.Rows[j]
		if left.CreateTime != right.CreateTime {
			if direction == Message_Search_Backward {
				return left.CreateTime < right.CreateTime
			}
			return left.CreateTime > right.CreateTime
		}
		if left.sortSeq != right.sortSeq {
			if direction == Message_Search_Backward {
				return left.sortSeq < right.sortSeq
			}
			return left.sortSeq > right.sortSeq
		}
		if direction == Message_Search_Backward {
			return left.LocalId < right.LocalId
		}
		return left.LocalId > right.LocalId
	})
	if len(list.Rows) > pageSize {
		list.Rows = list.Rows[:pageSize]
	}
	if direction == Message_Search_Backward {
		for i, j := 0, len(list.Rows)-1; i < j; i, j = i+1, j-1 {
			list.Rows[i], list.Rows[j] = list.Rows[j], list.Rows[i]
		}
	}
	list.Total = len(list.Rows)
	return list, nil
}

func (v *wechatV4Data) convertMessage(userName string, shard *wechatV4MessageDB, localID, serverID, localType, sortSeq, senderID, createTime, originSource int64, rawContent []byte, compression int64) (*WeChatMessage, error) {
	if compression == 4 && len(rawContent) > 0 {
		if v.decoder == nil {
			return nil, errors.New("zstd decoder is unavailable")
		}
		v.decoderMtx.Lock()
		decoded, err := v.decoder.DecodeAll(rawContent, nil)
		v.decoderMtx.Unlock()
		if err != nil {
			return nil, err
		}
		rawContent = decoded
	}
	content := string(rawContent)
	sender := shard.names[senderID]
	isGroup := strings.HasSuffix(userName, "@chatroom")
	if isGroup {
		if index := strings.Index(content, ":\n"); index > 0 && index < 256 {
			if sender == "" {
				sender = content[:index]
			}
			content = content[index+2:]
		}
	}
	isSender := 0
	if sender != "" && sender == v.selfName {
		isSender = 1
	} else if sender == "" && originSource == 2 {
		// Older 4.x builds may omit Name2Id. This fallback matches their
		// observed 1=incoming, 2=outgoing origin_source convention.
		isSender = 1
		sender = v.selfName
	}
	message := &WeChatMessage{
		LocalId:    int(localID),
		MsgSvrId:   strconv.FormatInt(serverID, 10),
		Type:       int(localType & 0xffffffff),
		SubType:    int((uint64(localType) >> 32) & 0xffffffff),
		IsSender:   isSender,
		CreateTime: createTime,
		sortSeq:    sortSeq,
		Talker:     userName,
		Content:    systemMsgParse(int(localType&0xffffffff), content),
		IsChatRoom: isGroup,
	}
	message.UserInfo.UserName = sender
	if message.Type == Wechat_Message_Type_Misc && strings.HasPrefix(strings.TrimSpace(content), "<") {
		v.provider.wechatMessageXMLContentHandle(message, []byte(content))
	}
	v.provider.wechatMessageEmojiHandle(message)
	v.provider.wechatMessageGetUserInfo(message)
	v.provider.wechatMessageVoipHandle(message)
	v.provider.wechatMessageVisitHandke(message)
	v.provider.wechatMessageLocationHandke(message)
	return message, nil
}

func (v *wechatV4Data) getMessageDate(userName string) (*WeChatMessageDate, error) {
	result := &WeChatMessageDate{Date: make([]string, 0)}
	unique := make(map[string]bool)
	for _, source := range v.messageSources(userName) {
		rows, err := source.shard.db.Query(fmt.Sprintf("SELECT DISTINCT strftime('%%Y-%%m-%%d', create_time, 'unixepoch', '+8 hours') FROM [%s]", source.table))
		if err != nil {
			return result, err
		}
		for rows.Next() {
			var date string
			if rows.Scan(&date) == nil && date != "" {
				unique[date] = true
			}
		}
		rows.Close()
	}
	for date := range unique {
		result.Date = append(result.Date, date)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(result.Date)))
	result.Total = len(result.Date)
	return result, nil
}

func (v *wechatV4Data) getChatRoomUserList(chatroom string) (*WeChatUserList, error) {
	list := &WeChatUserList{Users: make([]WeChatUserInfo, 0)}
	rows, err := v.contactDB.Query("SELECT c.username FROM chatroom_member AS m JOIN contact AS c ON c.id=m.member_id WHERE m.room_id=(SELECT id FROM chat_room WHERE username=?) ORDER BY c.username", chatroom)
	if err != nil {
		return list, err
	}
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && name != "" {
			names = append(names, name)
		}
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return list, rowsErr
	}
	for _, name := range names {
		info, err := v.provider.WechatGetUserInfoByNameOnCache(name)
		if err == nil {
			list.Users = append(list.Users, *info)
			list.Total++
		}
	}
	return list, nil
}

func wechatV4GetAccountInfo(resPath, prefixRes, accountName string) (*WeChatAccountInfo, error) {
	provider, err := createWechatV4DataProvider(resPath, prefixRes)
	if err != nil {
		return nil, err
	}
	defer provider.WechatWechatDataProviderClose()
	info := provider.SelfInfo
	return &WeChatAccountInfo{
		AccountName:     accountName,
		AliasName:       info.Alias,
		ReMarkName:      info.ReMark,
		NickName:        info.NickName,
		SmallHeadImgUrl: info.SmallHeadImgUrl,
		BigHeadImgUrl:   info.BigHeadImgUrl,
		LocalHeadImgUrl: info.LocalHeadImgUrl,
	}, nil
}
