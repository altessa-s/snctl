// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package cloud

import (
	"context"
	"iter"
	"time"

	sncloud "github.com/altessa-s/sncloud-go"
)

// fakeSessionAPI stands in for the library session calls. It records each call by name and returns f.err for the
// call named in failAt, or for every call when failAt is empty. It never talks to a server.
type fakeSessionAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeSessionAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// LogIn records the call and returns LoggedIn together with the scripted error.
func (f *fakeSessionAPI) LogIn(ctx context.Context, account, password string, country *int) (sncloud.LoginOutcome, error) {
	err := f.call("LogIn")
	return sncloud.LoggedIn, err
}

// SendVerificationCode records the call and returns the scripted error.
func (f *fakeSessionAPI) SendVerificationCode(ctx context.Context) error {
	err := f.call("SendVerificationCode")
	return err
}

// Verify records the call and returns the scripted error.
func (f *fakeSessionAPI) Verify(ctx context.Context, code string) error {
	err := f.call("Verify")
	return err
}

// LogOut records the call and returns the scripted error.
func (f *fakeSessionAPI) LogOut(ctx context.Context) error {
	err := f.call("LogOut")
	return err
}

// Account returns the account "synthetic", or an empty one when empty is set, with the scripted error.
func (f *fakeSessionAPI) Account() (string, error) {
	err := f.call("Account")
	if f.empty {
		var zero string
		return zero, err
	}

	return "synthetic", err
}

// Expiry returns no expiry time, with the scripted error.
func (f *fakeSessionAPI) Expiry() (*time.Time, error) {
	err := f.call("Expiry")
	if f.empty {
		var zero *time.Time
		return zero, err
	}

	return nil, err
}

// Close records the call and returns the scripted error.
func (f *fakeSessionAPI) Close() error {
	err := f.call("Close")
	return err
}

// fakeDeviceAPI stands in for the library device-file calls and returns fixed entries (a Note folder and
// Note/sample.txt) with the error scripted as in fakeSessionAPI.
type fakeDeviceAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeDeviceAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// List returns the Note folder and Note/sample.txt, or nothing when empty is set, with the scripted error.
func (f *fakeDeviceAPI) List(ctx context.Context, name string, recursive bool) ([]sncloud.DeviceEntry, error) {
	err := f.call("List")
	if f.empty {
		var zero []sncloud.DeviceEntry
		return zero, err
	}

	return []sncloud.DeviceEntry{{ID: 1, Name: "Note", Path: "Note", IsFolder: true}, {ID: 10, Name: "sample.txt", Path: "Note/sample.txt"}}, err
}

// EntryAt returns the entry Note/sample.txt, or nil when empty is set, with the scripted error.
func (f *fakeDeviceAPI) EntryAt(ctx context.Context, name string) (*sncloud.DeviceEntry, error) {
	err := f.call("EntryAt")
	if f.empty {
		var zero *sncloud.DeviceEntry
		return zero, err
	}

	return &sncloud.DeviceEntry{ID: 10, Name: "sample.txt", Path: "Note/sample.txt"}, err
}

// Download returns the file name "synthetic", or an empty one when empty is set, with the scripted error.
func (f *fakeDeviceAPI) Download(ctx context.Context, id sncloud.FileID, span *sncloud.ByteRange, p sncloud.Progress) (string, error) {
	err := f.call("Download")
	if f.empty {
		var zero string
		return zero, err
	}

	return "synthetic", err
}

// Upload returns the entry Note/sample.txt with the scripted error and uploads nothing.
func (f *fakeDeviceAPI) Upload(ctx context.Context, file, name string, p sncloud.Progress) (sncloud.DeviceEntry, error) {
	err := f.call("Upload")
	return sncloud.DeviceEntry{ID: 10, Name: "sample.txt", Path: "Note/sample.txt"}, err
}

// CreateFolder returns the entry Note/sample.txt with the scripted error and creates nothing.
func (f *fakeDeviceAPI) CreateFolder(ctx context.Context, name string, autorename bool) (sncloud.DeviceEntry, error) {
	err := f.call("CreateFolder")
	return sncloud.DeviceEntry{ID: 10, Name: "sample.txt", Path: "Note/sample.txt"}, err
}

// Move returns the entry Note/sample.txt, or nil when empty is set, with the scripted error.
func (f *fakeDeviceAPI) Move(ctx context.Context, id sncloud.FileID, name string, autorename bool) (*sncloud.DeviceEntry, error) {
	err := f.call("Move")
	if f.empty {
		var zero *sncloud.DeviceEntry
		return zero, err
	}

	return &sncloud.DeviceEntry{ID: 10, Name: "sample.txt", Path: "Note/sample.txt"}, err
}

// Delete records the call and returns the scripted error.
func (f *fakeDeviceAPI) Delete(ctx context.Context, id sncloud.FileID) error {
	err := f.call("Delete")
	return err
}

// WithSyncLock returns the scripted error, or else runs body with the lock reported as held, without a real lock.
func (f *fakeDeviceAPI) WithSyncLock(ctx context.Context, body func(context.Context, bool) error) error {
	if err := f.call("WithSyncLock"); err != nil {
		return err
	}

	return body(ctx, true)
}

// fakeWebAPI stands in for the library web calls (account, trash, listings) and returns fixed values with the error
// scripted as in fakeSessionAPI.
type fakeWebAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeWebAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// User returns the user named Reader with the scripted error.
func (f *fakeWebAPI) User(ctx context.Context) (sncloud.User, error) {
	err := f.call("User")
	return sncloud.User{Name: "Reader"}, err
}

// Capacity returns 1 byte used of 100 with the scripted error.
func (f *fakeWebAPI) Capacity(ctx context.Context) (sncloud.Capacity, error) {
	err := f.call("Capacity")
	return sncloud.Capacity{Used: 1, Total: 100}, err
}

// List returns one entry with ID 10, or nothing when empty is set, with the scripted error.
func (f *fakeWebAPI) List(ctx context.Context, id sncloud.FileID, order sncloud.SortOrder, ascending bool) ([]sncloud.Entry, error) {
	err := f.call("List")
	if f.empty {
		var zero []sncloud.Entry
		return zero, err
	}

	return []sncloud.Entry{{ID: 10}}, err
}

// Delete records the call and returns the scripted error.
func (f *fakeWebAPI) Delete(ctx context.Context, ids []sncloud.FileID, parent sncloud.FileID) error {
	err := f.call("Delete")
	return err
}

// RecycleBin returns one recycled entry, sample.txt, or nothing when empty is set, with the scripted error.
func (f *fakeWebAPI) RecycleBin(ctx context.Context, order sncloud.SortOrder, ascending bool) ([]sncloud.RecycledEntry, error) {
	err := f.call("RecycleBin")
	if f.empty {
		var zero []sncloud.RecycledEntry
		return zero, err
	}

	return []sncloud.RecycledEntry{{ID: 10, Name: "sample.txt"}}, err
}

// EmptyRecycleBin records the call and returns the scripted error.
func (f *fakeWebAPI) EmptyRecycleBin(ctx context.Context) error {
	err := f.call("EmptyRecycleBin")
	return err
}

// Location returns the location Note with folder ID 1 and the scripted error.
func (f *fakeWebAPI) Location(context.Context, sncloud.FileID) (sncloud.Location, error) {
	return sncloud.Location{Names: []string{"Note"}, IDs: []sncloud.FileID{1}}, f.call("Location")
}

// Restore records the call and returns the scripted error.
func (f *fakeWebAPI) Restore(ctx context.Context, ids []sncloud.FileID) error {
	err := f.call("Restore")
	return err
}

// fakeTasksAPI stands in for the library task calls and returns fixed lists and tasks with the error scripted as in
// fakeSessionAPI. Its tasks carry recurrence, links and a reminder so that edits can be checked to keep them.
type fakeTasksAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeTasksAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// Lists returns one list titled Reading, or nothing when empty is set, with the scripted error.
func (f *fakeTasksAPI) Lists(ctx context.Context) ([]sncloud.TaskList, error) {
	err := f.call("Lists")
	if f.empty {
		var zero []sncloud.TaskList
		return zero, err
	}

	return []sncloud.TaskList{{ID: "list", Title: "Reading"}}, err
}

// CreateList returns a list with ID "list" and the scripted error.
func (f *fakeTasksAPI) CreateList(ctx context.Context, title, id string) (sncloud.TaskList, error) {
	err := f.call("CreateList")
	return sncloud.TaskList{ID: "list"}, err
}

// RenameList records the call and returns the scripted error.
func (f *fakeTasksAPI) RenameList(ctx context.Context, id, title string) error {
	err := f.call("RenameList")
	return err
}

// DeleteList records the call and returns the scripted error.
func (f *fakeTasksAPI) DeleteList(ctx context.Context, id string) error {
	err := f.call("DeleteList")
	return err
}

// All returns one recurring task with links and a reminder, or nothing when empty is set, with the scripted error.
func (f *fakeTasksAPI) All(ctx context.Context) ([]sncloud.Task, error) {
	err := f.call("All")
	if f.empty {
		var zero []sncloud.Task
		return zero, err
	}

	return []sncloud.Task{{ID: "task", Title: "Read", Recurrence: new("daily"), Links: new("link"), IsReminderOn: true}}, err
}

// InList returns the same task as All, whatever list is asked for, with the scripted error.
func (f *fakeTasksAPI) InList(ctx context.Context, id string) ([]sncloud.Task, error) {
	err := f.call("InList")
	if f.empty {
		var zero []sncloud.Task
		return zero, err
	}

	return []sncloud.Task{{ID: "task", Title: "Read", Recurrence: new("daily"), Links: new("link"), IsReminderOn: true}}, err
}

// Create echoes task back with the scripted error.
func (f *fakeTasksAPI) Create(ctx context.Context, task sncloud.Task) (sncloud.Task, error) {
	err := f.call("Create")
	return task, err
}

// Update echoes task back with the scripted error.
func (f *fakeTasksAPI) Update(ctx context.Context, task sncloud.Task) (sncloud.Task, error) {
	err := f.call("Update")
	f.task = task

	return task, err
}

// Delete records the call and returns the scripted error.
func (f *fakeTasksAPI) Delete(ctx context.Context, id string) error {
	err := f.call("Delete")
	return err
}

// fakeDigestsAPI stands in for the library digest calls and returns fixed groups, tags and digests with ID 30, with
// the error scripted as in fakeSessionAPI.
type fakeDigestsAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeDigestsAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// Groups returns one group named Reading, or nothing when empty is set, with the scripted error.
func (f *fakeDigestsAPI) Groups(ctx context.Context) ([]sncloud.DigestGroup, error) {
	err := f.call("Groups")
	if f.empty {
		var zero []sncloud.DigestGroup
		return zero, err
	}

	return []sncloud.DigestGroup{{ID: 30, Name: "Reading"}}, err
}

// Tags returns one tag named tag, or nothing when empty is set, with the scripted error.
func (f *fakeDigestsAPI) Tags(ctx context.Context) ([]sncloud.DigestTag, error) {
	err := f.call("Tags")
	if f.empty {
		var zero []sncloud.DigestTag
		return zero, err
	}

	return []sncloud.DigestTag{{ID: 30, Name: "tag"}}, err
}

// List returns one digest with content "passage" and tag "tag", or nothing when empty is set, with the scripted
// error.
func (f *fakeDigestsAPI) List(ctx context.Context, group string) ([]sncloud.Digest, error) {
	err := f.call("List")
	if f.empty {
		var zero []sncloud.Digest
		return zero, err
	}

	return []sncloud.Digest{{ID: 30, Content: new("passage"), Tags: []string{"tag"}}}, err
}

// CreateGroup returns the identifier 30 with the scripted error.
func (f *fakeDigestsAPI) CreateGroup(ctx context.Context, name string, description *string, identifier string) (sncloud.DigestID, error) {
	err := f.call("CreateGroup")
	return 30, err
}

// CreateTag returns the identifier 30 with the scripted error.
func (f *fakeDigestsAPI) CreateTag(ctx context.Context, name string) (sncloud.DigestID, error) {
	err := f.call("CreateTag")
	return 30, err
}

// Create returns the identifier 30 with the scripted error.
func (f *fakeDigestsAPI) Create(ctx context.Context, draft sncloud.DigestDraft) (sncloud.DigestID, error) {
	err := f.call("Create")
	return 30, err
}

// UpdateGroup records the call and returns the scripted error.
func (f *fakeDigestsAPI) UpdateGroup(ctx context.Context, id sncloud.DigestID, name string, description *string) error {
	err := f.call("UpdateGroup")
	return err
}

// RenameTag records the call and returns the scripted error.
func (f *fakeDigestsAPI) RenameTag(ctx context.Context, id sncloud.DigestID, name string) error {
	err := f.call("RenameTag")
	return err
}

// Update records the call and returns the scripted error.
func (f *fakeDigestsAPI) Update(ctx context.Context, id sncloud.DigestID, draft sncloud.DigestDraft) error {
	err := f.call("Update")
	return err
}

// DeleteGroup records the call and returns the scripted error.
func (f *fakeDigestsAPI) DeleteGroup(ctx context.Context, id sncloud.DigestID) error {
	err := f.call("DeleteGroup")
	return err
}

// DeleteTag records the call and returns the scripted error.
func (f *fakeDigestsAPI) DeleteTag(ctx context.Context, id sncloud.DigestID) error {
	err := f.call("DeleteTag")
	return err
}

// Delete records the call and returns the scripted error.
func (f *fakeDigestsAPI) Delete(ctx context.Context, id sncloud.DigestID) error {
	err := f.call("Delete")
	return err
}

// ByID returns the same single digest as List, whatever identifiers are asked for, with the scripted error.
func (f *fakeDigestsAPI) ByID(ctx context.Context, ids []sncloud.DigestID) ([]sncloud.Digest, error) {
	err := f.call("ByID")
	if f.empty {
		var zero []sncloud.Digest
		return zero, err
	}

	return []sncloud.Digest{{ID: 30, Content: new("passage"), Tags: []string{"tag"}}}, err
}

// DownloadHandwriting returns the file name "synthetic", or an empty one when empty is set, with the scripted error.
func (f *fakeDigestsAPI) DownloadHandwriting(ctx context.Context, digest sncloud.Digest, p sncloud.Progress) (string, error) {
	err := f.call("DownloadHandwriting")
	if f.empty {
		var zero string
		return zero, err
	}

	return "synthetic", err
}

// UploadHandwriting returns a handwriting named comment.mark with the scripted error and uploads nothing.
func (f *fakeDigestsAPI) UploadHandwriting(ctx context.Context, file, name string, p sncloud.Progress) (sncloud.DigestHandwriting, error) {
	err := f.call("UploadHandwriting")
	return sncloud.DigestHandwriting{Name: "comment.mark"}, err
}

// fakeFeedAPI stands in for the library change feed and yields a single connected event.
type fakeFeedAPI struct {
	err    error
	calls  []string
	failAt string
	empty  bool
	task   sncloud.Task
}

// call records name and returns f.err if failAt is empty or equals name, otherwise nil.
func (f *fakeFeedAPI) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failAt == "" || f.failAt == name {
		return f.err
	}

	return nil
}

// Watch yields one connected change paired with f.err and then ends.
func (f *fakeFeedAPI) Watch(ctx context.Context) iter.Seq2[sncloud.Change, error] {
	return func(yield func(sncloud.Change, error) bool) {
		yield(sncloud.Change{Type: sncloud.ChangeConnected}, f.err)
	}
}
