package main

import (
	"errors"
	"fmt"
	"sync"
)

// ---------------------------------------------------------------- 忽略清单
// 用户在速查页标记“不再提醒”的任务,保存在程序目录 ignored.json
// (不可写时回退 %LOCALAPPDATA%\YanhektDDL),不上传。
// key 形如 "zy课程号#任务id",平台侧稳定,跨多次抓取生效。

const ignoreKeySep = "#"

func ignoreKey(zy, id string) string {
	return zy + ignoreKeySep + id
}

func splitIgnoreKey(key string) (zy, id string) {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == ignoreKeySep[0] {
			return key[:i], key[i+1:]
		}
	}
	return "", key
}

// ignoredFile 磁盘格式:忽略 key 列表(保持插入顺序,便于人工检查)
type ignoredFile struct {
	Ignored []string `json:"ignored"`
}

var ignoredMu sync.Mutex

// loadIgnored 读取忽略清单。文件很小且调用频率低(每次渲染/报告一次),
// 直接读盘不做缓存,避免“改了文件界面不知道”的一致性问题。
// 文件损坏时按空清单处理(用户最多损失一次点击)。
func loadIgnored() map[string]bool {
	ignoredMu.Lock()
	defer ignoredMu.Unlock()
	out := map[string]bool{}
	var f ignoredFile
	if loadJSON(dataPaths("ignored.json"), &f) {
		for _, k := range f.Ignored {
			if k != "" {
				out[k] = true
			}
		}
	}
	return out
}

// setIgnored 增删一个忽略标记并落盘。文件不存在视为空清单。
func setIgnored(key string, ignored bool) error {
	if key == "" {
		return errors.New("忽略标记不能为空")
	}
	if len(key) > 200 {
		return errors.New("忽略标记过长")
	}
	ignoredMu.Lock()
	defer ignoredMu.Unlock()

	var f ignoredFile
	loadJSON(dataPaths("ignored.json"), &f) // 文件损坏按空清单重建
	list := f.Ignored
	if ignored {
		found := false
		for _, k := range list {
			if k == key {
				found = true
				break
			}
		}
		if !found {
			list = append(list, key)
		}
	} else {
		out := list[:0]
		for _, k := range list {
			if k != key {
				out = append(out, k)
			}
		}
		list = out
	}
	f.Ignored = list
	if err := saveJSON(dataPaths("ignored.json"), f); err != nil {
		return fmt.Errorf("没有可用的忽略清单文件位置:%w", err)
	}
	return nil
}
