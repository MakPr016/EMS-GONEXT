package migrate

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// AppUserName is the database user the application connects as.
const AppUserName = "app"

// EnsureAppUser creates (or updates the password and roles of) the application user, bound only to
// the gonextApp role. Run by the migrator user (`cmd/migrate app-user`), after migrations.
func EnsureAppUser(ctx context.Context, d *mongo.Database, password string) (created bool, err error) {
	if len(password) < 16 {
		return false, fmt.Errorf("app user password must be at least 16 characters")
	}
	var info struct {
		Users []bson.M `bson:"users"`
	}
	if err := d.RunCommand(ctx, bson.D{{Key: "usersInfo", Value: AppUserName}}).Decode(&info); err != nil {
		return false, err
	}
	roles := bson.A{bson.D{{Key: "role", Value: AppRole.Name}, {Key: "db", Value: d.Name()}}}
	cmd := "createUser"
	if len(info.Users) > 0 {
		cmd = "updateUser"
	}
	err = d.RunCommand(ctx, bson.D{
		{Key: cmd, Value: AppUserName},
		{Key: "pwd", Value: password},
		{Key: "roles", Value: roles},
	}).Err()
	return cmd == "createUser", err
}
