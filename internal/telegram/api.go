package telegram

import (
	"context"

	"github.com/gotd/td/tg"
)

type api interface {
	MessagesGetDhConfig(context.Context, *tg.MessagesGetDhConfigRequest) (tg.MessagesDhConfigClass, error)
	ContactsGetContacts(context.Context, int64) (tg.ContactsContactsClass, error)
	ContactsResolvePhone(context.Context, string) (*tg.ContactsResolvedPeer, error)
	ContactsResolveUsername(context.Context, *tg.ContactsResolveUsernameRequest) (*tg.ContactsResolvedPeer, error)
	ContactsImportContacts(context.Context, []tg.InputPhoneContact) (*tg.ContactsImportedContacts, error)
	ContactsDeleteContacts(context.Context, []tg.InputUserClass) (tg.UpdatesClass, error)
	ContactsDeleteByPhones(context.Context, []string) (bool, error)
	UsersGetUsers(context.Context, []tg.InputUserClass) ([]tg.UserClass, error)
	MessagesSendMessage(context.Context, *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error)
	PhoneRequestCall(context.Context, *tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error)
	PhoneConfirmCall(context.Context, *tg.PhoneConfirmCallRequest) (*tg.PhonePhoneCall, error)
	PhoneAcceptCall(context.Context, *tg.PhoneAcceptCallRequest) (*tg.PhonePhoneCall, error)
	PhoneReceivedCall(context.Context, tg.InputPhoneCall) (bool, error)
	PhoneDiscardCall(context.Context, *tg.PhoneDiscardCallRequest) (tg.UpdatesClass, error)
	PhoneSendSignalingData(context.Context, *tg.PhoneSendSignalingDataRequest) (bool, error)
}
